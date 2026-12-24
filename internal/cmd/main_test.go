package cmd

import (
	"os"
	"testing"
)

// No test reads or writes the real home folder: whoami and the root
// help look for the using-aveline skill under it.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "aveline-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	os.Unsetenv("AVELINE_COMMAND")
	// The test binary's own name is not a command's name: the tests run
	// as `aveline`, and those about the name stand in their own.
	programName = func() string { return "aveline" }
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
