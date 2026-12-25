package resources

import (
	"os"
	"testing"

	"github.com/metorial/cli/internal/commandutil"
	"github.com/metorial/cli/internal/config"
	"github.com/metorial/cli/internal/terminal"
)

func TestMain(m *testing.M) {
	config.SetSecretsBackend(nil)
	commandutil.RegisterTemplateFuncs()
	commandutil.ConfigureHelpFeatures(terminal.Features{})
	os.Exit(m.Run())
}
