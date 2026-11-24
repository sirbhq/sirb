package tmux

import (
	"os"
	"testing"

	"github.com/sirbhq/sirb/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }
