package daemon

import (
	"os"
	"testing"
)

// Git for Windows converts line endings on checkout by default. The tests compare file contents,
// so they switch that off for every git process, including those the daemon starts.
func TestMain(m *testing.M) {
	for k, v := range map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "core.autocrlf",
		"GIT_CONFIG_VALUE_0": "false",
	} {
		if err := os.Setenv(k, v); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
