package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

func loadEnv(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for k, v := range parseEnv(string(data)) {
		if _, exists := os.LookupEnv(k); !exists {
			if err := os.Setenv(k, v); err != nil {
				return fmt.Errorf("set environment variable %s: %w", k, err)
			}
		}
	}
	return nil
}

// Keep dollar signs literal. Quoted values may span multiple lines, and
// only double quotes expand a backslash followed by n into a newline.
func parseEnv(input string) map[string]string {
	const spaces = " \t\n"
	values := make(map[string]string)
	input = strings.Trim(strings.ReplaceAll(input, "\r", ""), spaces)
	for input != "" {
		if input[0] == '#' || input[0] == '\n' {
			_, input, _ = strings.Cut(input, "\n")
			continue
		}
		pos := strings.IndexAny(input, "=\n")
		if pos < 0 {
			break
		}
		key := strings.Trim(input[:pos], spaces)
		delim := input[pos]
		input = input[pos+1:]
		if delim == '\n' {
			input = strings.Trim(input, spaces)
			continue
		}
		if input == "" || input[0] == '\n' {
			values[key] = ""
			continue
		}
		input = strings.Trim(input, spaces)
		if key == "" {
			continue
		}
		key = strings.Trim(strings.TrimPrefix(key, "export "), spaces)
		if input != "" && strings.ContainsRune("'\x22\x60", rune(input[0])) {
			quote := input[0]
			value, after, closed := strings.Cut(input[1:], string(quote))
			if !closed {
				values[key], input, _ = strings.Cut(input, "\n")
				continue
			}
			if quote == '"' {
				value = strings.ReplaceAll(value, "\\n", "\n")
			}
			values[key] = value
			_, input, _ = strings.Cut(after, "\n")
			continue
		}
		line, rest, _ := strings.Cut(input, "\n")
		value, _, _ := strings.Cut(line, "#")
		values[key] = strings.Trim(value, spaces)
		input = strings.Trim(rest, spaces)
	}
	return values
}
