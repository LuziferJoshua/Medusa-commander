package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCrashLog(t *testing.T) {
	if os.Getenv("MEDUSA_CRASHTEST") != "" { // Kindprozess: stürzt absichtlich ab
		CrashLog()
		CrashStep("Test")
		go func() { var m map[string]int; m["x"] = 1 }()
		select {}
	}
	sortHome(t)
	c := exec.Command(os.Args[0], "-test.run", "TestCrashLog$")
	c.Env = append(os.Environ(), "MEDUSA_CRASHTEST=1")
	c.Run()
	b, _ := os.ReadFile(crashPath())
	if s := string(b); !strings.Contains(s, "Schritt") || !strings.Contains(s, "crashlog_test.go") || crashOf(s) != "panic: assignment to entry in nil map" {
		t.Errorf("%q %q", crashOf(s), s)
	}
	for log, want := range map[string]string{
		"":                        "",
		"=== Start a\npanic: x\n": "panic: x",
		"=== Start a\npanic: x\n=== Start b\n=== Ende": "",
		"=== Start a\nSchritt 1\n":                     "",
	} {
		if g := crashOf(log); g != want {
			t.Errorf("%q: %q", log, g)
		}
	}
}

// Eine beschädigte Einstellungsdatei wird aufgehoben, nicht einfach überschrieben.
func TestConfigBroken(t *testing.T) {
	sortHome(t)
	c := defaultConfig()
	c.Left = "links"
	c.save()
	if g := loadConfig(); g.Left != "links" {
		t.Error(g.Left)
	}
	os.WriteFile(appDir()+"/config.json", []byte(`{"Left":"li`), 0o644)
	if g := loadConfig(); g.Left != "" && g.Left != defaultConfig().Left {
		t.Error(g.Left)
	}
	if b, _ := os.ReadFile(appDir() + "/config-beschaedigt.json"); string(b) != `{"Left":"li` {
		t.Errorf("%q", b)
	}
}
