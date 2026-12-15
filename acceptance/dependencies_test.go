//go:build !acceptance_bundle

package acceptance

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const agentPackage = modulePath + "/cmd/remote-agent"

// linkedModules lists, for each package that ships, the modules besides this
// one and the standard library that may be linked into it. A dependency has
// to be robust: mature, maintained and widely used. Adding a line here is
// where that gets reviewed.
//
// The library that checks responses against the API description is for the
// suite only (ADR 0022). It is in go.mod, so nothing but this test stops it,
// or anything it brings along, from reaching what ships.
var linkedModules = map[string][]string{
	agentPackage: {
		// The command-line parser.
		"github.com/alecthomas/kong",
		// Operating system interfaces that the standard library does not
		// have, reached without cgo (ADR 0024): job objects and the console
		// on Windows.
		"golang.org/x/sys",
	},
	// The client and its shared credential reader use no external modules (ADR 0021).
	modulePath + "/client": {},
}

func TestShippedPackagesLinkOnlyAgreedModules(t *testing.T) {
	covers(t, "ADR 0011", "ADR 0021", "ADR 0022")
	t.Parallel()
	for pkg, allowed := range linkedModules {
		// Build tags select different files, and so different imports,
		// for each target.
		for _, target := range []string{"linux/amd64", "linux/arm64", "windows/amd64", "darwin/arm64"} {
			t.Run(strings.TrimPrefix(pkg, modulePath+"/")+" on "+target, func(t *testing.T) {
				for _, module := range modulesLinkedInto(t, pkg, target) {
					if module != modulePath && !slices.Contains(allowed, module) {
						t.Errorf("%s links %s, which is not an agreed dependency", pkg, module)
					}
				}
			})
		}
	}
}

// modulesLinkedInto returns the module of every package that pkg depends on
// when built for target. Standard library packages have no module and are left
// out.
func modulesLinkedInto(t *testing.T, pkg, target string) []string {
	t.Helper()
	list := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}", pkg)
	goos, goarch, _ := strings.Cut(target, "/")
	list.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	list.Stderr = os.Stderr
	output, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	modules := strings.Fields(string(output))
	if len(modules) == 0 {
		t.Fatal("go list named no module; the check is not looking at anything")
	}
	return modules
}

// The restart experiment runs the real agent through the client. It needs
// no extra modules to control the unit (ADR 0040).
func TestSystemdExperimentNeedsNoExternalModules(t *testing.T) {
	covers(t, "ADR 0040")
	t.Parallel()
	for _, target := range []string{"linux/amd64", "linux/arm64"} {
		for _, module := range modulesLinkedInto(t, modulePath+"/experiments/systemd", target) {
			if module != modulePath {
				t.Errorf("systemd restart experiment links %s", module)
			}
		}
	}
}
