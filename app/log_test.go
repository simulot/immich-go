package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/simulot/immich-go/internal/loghelper"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogDirectory(t *testing.T) {
	t.Cleanup(func() { loghelper.SetGlobalLogger(nil) })

	parse := func(t *testing.T, args ...string) *Log {
		t.Helper()
		log := &Log{}
		flags := pflag.NewFlagSet("immich-go", pflag.ContinueOnError)
		log.RegisterFlags(flags)
		require.NoError(t, flags.Parse(args))
		return log
	}
	open := func(t *testing.T, args ...string) *Log {
		t.Helper()
		log := parse(t, args...)
		require.NoError(t, log.OpenLogFile())
		file, ok := log.mainWriter.(*os.File)
		require.True(t, ok)
		t.Cleanup(func() { assert.NoError(t, file.Close()) })
		return log
	}

	t.Run("creates a distinct timestamped log for each run", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "portable app", "logs")
		first := open(t, "--log-dir", dir)
		second := open(t, "--log-dir", dir)
		require.NotEqual(t, first.File, second.File)

		for _, log := range []*Log{first, second} {
			assert.Equal(t, dir, filepath.Dir(log.File))
			assert.Regexp(t, `^immich-go_\d{4}-\d\d-\d\d_\d\d-\d\d-\d\d-.*\.log$`, filepath.Base(log.File))
		}
		first.Info("first run")
		second.Info("second run")
		firstContents, err := os.ReadFile(first.File)
		require.NoError(t, err)
		secondContents, err := os.ReadFile(second.File)
		require.NoError(t, err)
		assert.Contains(t, string(firstContents), "first run")
		assert.NotContains(t, string(firstContents), "second run")
		assert.Contains(t, string(secondContents), "second run")
		assert.NotContains(t, string(secondContents), "first run")
	})

	t.Run("explicit log file takes precedence", func(t *testing.T) {
		base := t.TempDir()
		path := filepath.Join(base, "exact.log")
		log := open(t, "--log-dir", filepath.Join(base, "unused"), "--log-file", path)
		assert.Equal(t, path, log.File)
		assert.FileExists(t, path)
		assert.NoDirExists(t, filepath.Join(base, "unused"))
	})

	t.Run("cannot use a file as the log directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "existing-file")
		require.NoError(t, os.WriteFile(dir, []byte("keep me"), 0o600))
		log := parse(t, "--log-dir", dir)
		assert.Error(t, log.OpenLogFile())
		assert.Nil(t, log.mainWriter)
		data, err := os.ReadFile(dir)
		require.NoError(t, err)
		assert.Equal(t, "keep me", string(data))
	})
}
