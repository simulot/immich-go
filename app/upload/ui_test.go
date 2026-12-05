package upload

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/stretchr/testify/require"
)

func TestUploadCompletionModalShowsExitPrompt(t *testing.T) {
	for _, tt := range []struct {
		name    string
		message string
	}{
		{name: "successful upload"},
		{name: "upload with errors", message: "Some errors have occurred. Look at the log file for details\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			screen := tcell.NewSimulationScreen("UTF-8")
			require.NoError(t, screen.Init())
			t.Cleanup(screen.Fini)
			screen.SetSize(100, 24)

			modal := newModal(tt.message)
			width, height := screen.Size()
			modal.SetRect(0, 0, width, height)
			modal.Draw(screen)
			screen.Show()

			cells, columns, _ := screen.GetContents()
			var visible strings.Builder
			for i, cell := range cells {
				visible.WriteString(string(cell.Runes))
				if (i+1)%columns == 0 {
					visible.WriteByte('\n')
				}
			}
			rendered := visible.String()
			require.Contains(t, rendered, "Upload completed")
			require.Contains(t, rendered, "You can quit the program safely.")
			if tt.message != "" {
				require.Contains(t, rendered, strings.TrimSpace(tt.message))
			}
			require.Contains(t, rendered, "Press the [enter] key to exit.", "the prompt should be visible before scrolling")
		})
	}
}
