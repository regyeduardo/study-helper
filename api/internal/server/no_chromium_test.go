package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// T207 (FR-084; dono: "0 chromium", "o backend é 100% go"): the server's image has no Chromium and no Node, and no job of the account
// can fall to a browser: every call runs in Go or fails saying why (TestNoCallOfTheAppIsLeftWithoutARunnerInGo).
func TestTheServerImageHasNoChromiumNorNode(t *testing.T) {
	raw, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	// the build stage compiles Go; what matters is what the running image installs and is told to use
	text := strings.ToLower(string(raw))
	for _, banned := range []string{"chromium", "chrome", "nodejs", "node:", "npm ", "playwright", "puppeteer"} {
		if strings.Contains(text, banned) {
			t.Errorf("the image still mentions %q", banned)
		}
	}
	if regexp.MustCompile(`(?m)^env .*estudo_chromium`).MatchString(text) {
		t.Error("the image still points the jobs at a Chromium")
	}
}
