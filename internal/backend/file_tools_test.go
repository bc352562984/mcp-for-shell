package backend

import "testing"

func TestSSHFileToolsPreserveExistingTokenScopes(t *testing.T) {
	legacyKeys := []string{"read_file", "write_file", "edit_file"}
	for _, key := range legacyKeys {
		t.Run(key, func(t *testing.T) {
			tool := "ssh_" + key
			if !grants(record{}, tool) {
				t.Fatal("default token lost access to", tool)
			}
			if grants(record{"toolScope": []string{}}, tool) {
				t.Fatal("empty tool scope authorized", tool)
			}
			for _, scope := range legacyKeys {
				token := record{"toolScope": []string{scope}}
				if got := grants(token, tool); got != (scope == key) {
					t.Errorf("legacy scope %q grants %q = %v", scope, tool, got)
				}
			}
		})
	}
}
