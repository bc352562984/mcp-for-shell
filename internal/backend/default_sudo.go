package backend

import (
	"fmt"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Insert sudo at executable command words, so a sudoers rule for e.g. systemctl
// still checks systemctl and its arguments. The login shell retains ownership
// of its control flow, expansions and redirections. Preserve source text, in
// particular quoted arguments, comments, and here-documents.
func commandForServer(s record, command string, batch bool) (string, bool, error) {
	if batch || flag(s, "readonly") || !flag(s, "defaultSudo") {
		return command, sudoWord.MatchString(command), nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(command), "")
	if err != nil {
		return "", false, fmt.Errorf("解析默认 sudo 命令: %w", err)
	}
	functions := map[string]bool{}
	syntax.Walk(file, func(n syntax.Node) bool {
		if f, ok := n.(*syntax.FuncDecl); ok && f.Name != nil {
			functions[f.Name.Value] = true
		}
		return true
	})
	var positions []int
	explicit := false
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		word := executable(call.Args)
		if word == nil {
			return true
		}
		name := literalName(word.Parts)
		if name == "sudo" || name == "/usr/bin/sudo" || name == "/bin/sudo" {
			explicit = true
			return true
		}
		if functions[name] || shellBuiltin(name) {
			return true
		}
		positions = append(positions, int(word.Pos().Offset()))
		return true
	})
	if len(positions) == 0 {
		return command, explicit, nil
	}
	slices.Sort(positions)
	var out strings.Builder
	prev := 0
	for _, pos := range positions {
		out.WriteString(command[prev:pos])
		out.WriteString("/usr/bin/sudo -n -- ")
		prev = pos
	}
	out.WriteString(command[prev:])
	return out.String(), true, nil
}

// Only static text identifies sudo or a builtin; expansions must be left to sh.
func literalName(parts []syntax.WordPart) string {
	var out strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			out.WriteString(p.Value)
		case *syntax.SglQuoted:
			out.WriteString(p.Value)
		case *syntax.DblQuoted:
			value := literalName(p.Parts)
			if value == "" && len(p.Parts) != 0 {
				return ""
			}
			out.WriteString(value)
		default:
			return ""
		}
	}
	return out.String()
}

func executable(words []*syntax.Word) *syntax.Word {
	for len(words) > 0 {
		switch literalName(words[0].Parts) {
		case "command":
			words = words[1:]
			if len(words) > 0 && words[0].Lit() == "-p" {
				words = words[1:]
			}
			if len(words) > 0 && (words[0].Lit() == "-v" || words[0].Lit() == "-V") {
				return nil
			}
		case "exec":
			words = words[1:]
		default:
			return words[0]
		}
		if len(words) > 0 && words[0].Lit() == "--" {
			words = words[1:]
		}
	}
	return nil
}

func shellBuiltin(name string) bool {
	switch name {
	case ":", ".", "[", "alias", "bg", "break", "cd", "continue", "echo", "eval", "exit", "export", "false", "fc", "fg", "getopts", "hash", "jobs", "local", "printf", "pwd", "read", "readonly", "return", "set", "shift", "test", "times", "trap", "true", "type", "ulimit", "umask", "unalias", "unset", "wait":
		return true
	}
	return false
}

// With the usual sudoers tty timestamp policy, non-interactive ssh sessions
// otherwise get a ticket bound to a parent PID. A pipeline, subshell or exec
// can change that parent. Use a private controlling tty where util-linux is
// available, but send authentication and command I/O over the SSH pipes.
// The tty never receives the password and the command still runs with EOF on stdin.
func sudoTerminal(launch string) string {
	const usePipes = "exec 1>&3 2>&4 0<&5 3>&- 4>&- 5<&-\n"
	child := "exec /bin/sh -c " + quote(usePipes+launch)
	return "case \"$(LC_ALL=C /usr/bin/script --version 2>/dev/null)\" in\n" +
		"*util-linux*) exec 3>&1 4>&2 5<&0\n" +
		"SHELL=/bin/sh exec /usr/bin/script -qec " + quote(child) + " /dev/null </dev/null >/dev/null ;;\nesac\n" + launch
}
