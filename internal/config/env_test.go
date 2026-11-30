package config

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDotenvMatchesNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node reference parser unavailable")
	}
	for _, fixture := range []string{
		"EMPTY=\r\nA=x # ignored\r\nexport B=\"$A # literal\"\r\nA=last",
		"X=\"first\\nsecond\"\nY='first\nsecond'\nZ=\x60quoted # text\x60",
		"irrelevant\nBLANK=   \nX=1\nexport E=\nOPEN='unterminated\nEND=ok",
		" KEY.ONE=left=right\n# ignored=too\nUNICODE=汉字\n",
	} {
		cmd := exec.Command(node, "-e", "process.stdout.write(JSON.stringify(require('node:util').parseEnv(require('node:fs').readFileSync(0,'utf8'))))")
		cmd.Stdin = strings.NewReader(fixture)
		b, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var want map[string]string
		if err := json.Unmarshal(b, &want); err != nil {
			t.Fatal(err)
		}
		if got := parseEnv(fixture); !maps.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestLoadEnvWithoutNode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MCPS_EXISTING", "original")
	const key = "MCPS_DOTENV_FIXTURE_63BC"
	if _, exists := os.LookupEnv(key); exists {
		t.Skip("test variable already set")
	}
	t.Cleanup(func() { os.Unsetenv(key) })
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("MCPS_EXISTING=new\n"+key+"='pass$word#'"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadEnv(path); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("MCPS_EXISTING") != "original" || os.Getenv(key) != "pass$word#" {
		t.Fatal("dotenv precedence or quoting changed")
	}
}
