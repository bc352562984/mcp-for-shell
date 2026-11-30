package backend

import "testing"

func TestDefaultSudoUsesActualCommandWords(t *testing.T) {
	const prefix = "/usr/bin/sudo -n -- "
	for _, tc := range []struct {
		cmd, want string
		elevated  bool
	}{
		{"id -u", prefix + "id -u", true},
		{"id -u && whoami", prefix + "id -u && " + prefix + "whoami", true},
		{"sudo -u daemon id; /usr/bin/sudo id", "sudo -u daemon id; /usr/bin/sudo id", true},
		{"printf '%s' 'sudo id' | wc -c", "printf '%s' 'sudo id' | " + prefix + "wc -c", true},
		{"cd /tmp && command id -u", "cd /tmp && command " + prefix + "id -u", true},
		{"show() { id -u; }; show", "show() { " + prefix + "id -u; }; show", true},
		{"echo \"$(whoami)\"", "echo \"$(" + prefix + "whoami)\"", true},
		{"test -n x && [ x = x ]", "test -n x && [ x = x ]", false},
		{"cat <<'EOF'\nsudo literal\nEOF\n", prefix + "cat <<'EOF'\nsudo literal\nEOF\n", true},
		{"# sudo is a comment\ncd /tmp", "# sudo is a comment\ncd /tmp", false},
		{"'sudo' id -u", "'sudo' id -u", true},
	} {
		got, elevated, err := commandForServer(record{"defaultSudo": true}, tc.cmd, false)
		if err != nil || got != tc.want || elevated != tc.elevated {
			t.Errorf("%q: got %q, %v, %v", tc.cmd, got, elevated, err)
		}
	}
	for _, tc := range []struct {
		s     record
		batch bool
	}{
		{record{}, false}, {record{"defaultSudo": true}, true}, {record{"defaultSudo": true, "readonly": true}, false},
	} {
		got, elevated, err := commandForServer(tc.s, "id -u", tc.batch)
		if err != nil || got != "id -u" || elevated {
			t.Errorf("unexpected elevation: %q, %v, %v", got, elevated, err)
		}
	}
}
