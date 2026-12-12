package workarounds_test

import (
	"testing"

	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/workarounds"
	"github.com/katbyte/pandorest/config"
	"github.com/katbyte/pandorest/importer"
	pandorest "github.com/katbyte/pandorest/importer/workarounds"
	"github.com/katbyte/pandorest/jsonrpc"
	"github.com/katbyte/pandorest/openapi"
)

// root is the repository root from this package, which is where the service's paths are relative to.
const root = "../../.."

// load reads a fresh copy of the list of commands, the highest release there is, as the document pandorest makes of it.
func load(service string) (*openapi.Spec, error) {
	svc, _ := config.Find(workarounds.Services, service)
	svc, err := svc.In(root).Resolve()
	if err != nil {
		return nil, err
	}
	spec, _, err := jsonrpc.LoadWith(svc.Path(svc.Spec), svc.Name, svc.Version, jsonrpc.Options{Separator: svc.MethodSeparator, Ungrouped: svc.Ungrouped})

	return spec, err
}

// Every workaround fixes something the list of commands gets wrong, and would notice it put right: one no longer needed fails the import and
// names itself, rather than doing nothing for ever.
func TestWorkarounds(t *testing.T) {
	t.Parallel()

	if err := pandorest.Verify(workarounds.All, load); err != nil {
		t.Fatal(err)
	}
}

// Every kind of id reaches a place in the list of commands, no two claim one, and every exception named is still there.
func TestIDs(t *testing.T) {
	t.Parallel()

	spec, err := load(workarounds.Service)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pandorest.Apply(workarounds.All, workarounds.Service, spec, func(string) {}); err != nil {
		t.Fatal(err)
	}

	svc, _ := config.Find(workarounds.Services, workarounds.Service)
	if err := importer.VerifyIDs(svc, spec); err != nil {
		t.Error(err)
	}
}

// The settings name a list of commands that is checked in, and every workaround is for the one service there is.
func TestServices(t *testing.T) {
	t.Parallel()

	svc, ok := config.Find(workarounds.Services, workarounds.Service)
	if !ok {
		t.Fatalf("no service named %s", workarounds.Service)
	}
	svc, err := svc.In(root).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if svc.Version == "" || svc.Spec == "" || svc.Definitions == "" {
		t.Errorf("the service resolved to %+v: a document and where its definitions go", svc)
	}

	for _, w := range workarounds.All {
		if w.Service() != workarounds.Service {
			t.Errorf("%s is for %s, which is no service here", w.Name(), w.Service())
		}
	}
}

// A command is named as a read once, in order, so a new one is put where a reader looks for it.
func TestTheReadsAreInOrderAndNamedOnce(t *testing.T) {
	t.Parallel()

	reads := workarounds.Services[0].Reads
	if len(reads) == 0 {
		t.Fatal("no command is named as a read")
	}
	for i := 1; i < len(reads); i++ {
		if reads[i] <= reads[i-1] {
			t.Errorf("%s comes after %s: the reads are kept in order, each once", reads[i], reads[i-1])
		}
	}
}
