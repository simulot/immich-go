package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	cm := New()
	assert.NotNil(t, cm)
	assert.NotNil(t, cm.v)
	assert.NotNil(t, cm.origins)
	assert.False(t, cm.processed)
	assert.Nil(t, cm.command)
}

func TestInit(t *testing.T) {
	tests := []struct {
		name    string
		cfgFile string
		setup   func() string // returns temp dir path
		wantErr bool
	}{
		{
			name:    "no config file specified",
			cfgFile: "",
			setup:   func() string { return "" },
			wantErr: false,
		},
		{
			name:    "config file exists",
			cfgFile: "",
			setup: func() string {
				dir := t.TempDir()
				file := filepath.Join(dir, "immich-go.toml")
				err := os.WriteFile(file, []byte("test = \"value\""), 0o644)
				require.NoError(t, err)
				return dir
			},
			wantErr: false,
		},
		{
			name:    "specified config file exists",
			cfgFile: "",
			setup: func() string {
				dir := t.TempDir()
				file := filepath.Join(dir, "custom.toml")
				err := os.WriteFile(file, []byte("test = \"value\""), 0o644)
				require.NoError(t, err)
				return file
			},
			wantErr: false,
		},
		{
			name:    "specified config file does not exist",
			cfgFile: "/nonexistent/file.toml",
			setup:   func() string { return "" },
			wantErr: true, // viper does error when specific config file doesn't exist
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := New()
			var originalDir string
			if tt.setup != nil {
				if tempDir := tt.setup(); tempDir != "" {
					if strings.HasSuffix(tempDir, ".toml") {
						tt.cfgFile = tempDir
					} else {
						originalDir, _ = os.Getwd()
						err := os.Chdir(tempDir)
						require.NoError(t, err)
						t.Cleanup(func() {
							err := os.Chdir(originalDir)
							if err != nil {
								t.Logf("Failed to restore directory: %v", err)
							}
						})
					}
				}
			}

			err := cm.Init(tt.cfgFile)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestProcessCommand(t *testing.T) {
	tests := []struct {
		name        string
		setupCmd    func() *cobra.Command
		setupEnv    func()
		cleanupEnv  func()
		checkOrigin func(t *testing.T, cm *ConfigurationManager, cmd *cobra.Command)
		wantErr     bool
	}{
		{
			name: "simple command with flags",
			setupCmd: func() *cobra.Command {
				cmd := &cobra.Command{Use: "test"}
				cmd.Flags().String("test-flag", "default", "test flag")
				return cmd
			},
			checkOrigin: func(t *testing.T, cm *ConfigurationManager, cmd *cobra.Command) {
				flag := cmd.Flags().Lookup("test-flag")
				origin := cm.GetFlagOrigin(cmd, flag)
				assert.Equal(t, OriginDefault, origin)
			},
		},
		{
			name: "command with CLI provided flag",
			setupCmd: func() *cobra.Command {
				cmd := &cobra.Command{Use: "test"}
				cmd.Flags().String("test-flag", "default", "test flag")
				err := cmd.Flags().Set("test-flag", "cli-value")
				require.NoError(t, err)
				return cmd
			},
			checkOrigin: func(t *testing.T, cm *ConfigurationManager, cmd *cobra.Command) {
				flag := cmd.Flags().Lookup("test-flag")
				origin := cm.GetFlagOrigin(cmd, flag)
				assert.Equal(t, OriginCLI, origin)
			},
		},
		{
			name: "command with environment variable",
			setupCmd: func() *cobra.Command {
				cmd := &cobra.Command{Use: "test"}
				cmd.Flags().String("test-flag", "default", "test flag")
				return cmd
			},
			setupEnv: func() {
				os.Setenv("IMMICH_GO_TEST_FLAG", "env-value")
			},
			cleanupEnv: func() {
				os.Unsetenv("IMMICH_GO_TEST_FLAG")
			},
			checkOrigin: func(t *testing.T, cm *ConfigurationManager, cmd *cobra.Command) {
				flag := cmd.Flags().Lookup("test-flag")
				origin := cm.GetFlagOrigin(cmd, flag)
				assert.Equal(t, OriginEnvironment, origin)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := New()
			err := cm.Init("")
			require.NoError(t, err)

			if tt.setupEnv != nil {
				tt.setupEnv()
			}
			if tt.cleanupEnv != nil {
				defer tt.cleanupEnv()
			}

			cmd := tt.setupCmd()
			err = cm.ProcessCommand(cmd)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				if tt.checkOrigin != nil {
					tt.checkOrigin(t, cm, cmd)
				}
			}
		})
	}
}

func TestProcessCommand_WithConfigFile(t *testing.T) {
	// Create config file before Init
	file := "immich-go.toml"
	err := os.WriteFile(file, []byte("test-flag = \"config-value\""), 0o644)
	require.NoError(t, err)
	defer os.Remove(file)

	cm := New()
	err = cm.Init("")
	require.NoError(t, err)

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("test-flag", "default", "test flag")

	err = cm.ProcessCommand(cmd)
	assert.NoError(t, err)

	flag := cmd.Flags().Lookup("test-flag")
	origin := cm.GetFlagOrigin(cmd, flag)
	assert.Equal(t, OriginConfigFile, origin)
}

func TestGetViperKey(t *testing.T) {
	tests := []struct {
		name     string
		setupCmd func() (*cobra.Command, *pflag.Flag)
		expected string
	}{
		{
			name: "root command flag",
			setupCmd: func() (*cobra.Command, *pflag.Flag) {
				cmd := &cobra.Command{Use: "root"}
				cmd.Flags().String("test", "value", "")
				flag := cmd.Flags().Lookup("test")
				return cmd, flag
			},
			expected: "test",
		},
		{
			name: "subcommand local flag",
			setupCmd: func() (*cobra.Command, *pflag.Flag) {
				rootCmd := &cobra.Command{Use: "root"}
				subCmd := &cobra.Command{Use: "sub"}
				rootCmd.AddCommand(subCmd)
				subCmd.Flags().String("local-flag", "value", "")
				flag := subCmd.Flags().Lookup("local-flag")
				return subCmd, flag
			},
			expected: "sub.local-flag",
		},
		{
			name: "subcommand inherited persistent flag",
			setupCmd: func() (*cobra.Command, *pflag.Flag) {
				rootCmd := &cobra.Command{Use: "root"}
				rootCmd.PersistentFlags().String("persistent-flag", "value", "")
				subCmd := &cobra.Command{Use: "sub"}
				rootCmd.AddCommand(subCmd)
				// The flag should be available on the subcommand
				flag := subCmd.PersistentFlags().Lookup("persistent-flag")
				if flag == nil {
					// If not found, it might be inherited but not yet looked up
					flag = rootCmd.PersistentFlags().Lookup("persistent-flag")
				}
				return subCmd, flag
			},
			expected: "persistent-flag",
		},
		{
			name: "deeply nested subcommand",
			setupCmd: func() (*cobra.Command, *pflag.Flag) {
				rootCmd := &cobra.Command{Use: "root"}
				midCmd := &cobra.Command{Use: "mid"}
				rootCmd.AddCommand(midCmd)
				subCmd := &cobra.Command{Use: "sub"}
				midCmd.AddCommand(subCmd)
				subCmd.Flags().String("deep-flag", "value", "")
				flag := subCmd.Flags().Lookup("deep-flag")
				return subCmd, flag
			},
			expected: "mid.sub.deep-flag",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, flag := tt.setupCmd()
			key := getViperKey(cmd, flag)
			assert.Equal(t, tt.expected, key)
		})
	}
}

func TestProcessCommandNestedPersistentFlag(t *testing.T) {
	const rootConfig = "concurrent-tasks: 2\n"
	const leafConfig = "upload:\n  from-folder:\n    concurrent-tasks: 3\n"
	for _, tc := range []struct {
		name       string
		config     string
		env        string
		legacyEnv  string
		fromRoot   bool
		args       []string
		want       int
		wantOrigin string
	}{
		{name: "root value", config: rootConfig, want: 2, wantOrigin: OriginConfigFile},
		{name: "root environment", config: rootConfig, env: "4", want: 4, wantOrigin: OriginEnvironment},
		{name: "explicit CLI wins", config: rootConfig, env: "4", args: []string{"--concurrent-tasks=7"}, want: 7, wantOrigin: OriginCLI},
		{name: "saved leaf value still works", config: leafConfig, want: 3, wantOrigin: OriginConfigFile},
		{name: "root value wins over old leaf value", config: rootConfig + leafConfig, want: 2, wantOrigin: OriginConfigFile},
		{name: "old leaf environment", config: "{}", legacyEnv: "6", want: 6, wantOrigin: OriginEnvironment},
		{name: "recursive root processing preserves origin", config: rootConfig, fromRoot: true, want: 2, wantOrigin: OriginConfigFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("IMMICH_GO_CONCURRENT_TASKS", tc.env)
			t.Setenv("IMMICH_GO_UPLOAD_FROM_FOLDER_CONCURRENT_TASKS", tc.legacyEnv)
			file := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(file, []byte(tc.config), 0o600))
			cm := New()
			require.NoError(t, cm.Init(file))

			root := &cobra.Command{Use: "immich-go"}
			upload := &cobra.Command{Use: "upload"}
			folder := &cobra.Command{Use: "from-folder"}
			root.PersistentFlags().Int("concurrent-tasks", 5, "workers")
			root.AddCommand(upload)
			upload.AddCommand(folder)
			folder.RunE = func(cmd *cobra.Command, _ []string) error {
				if tc.fromRoot {
					return cm.ProcessCommand(root)
				}
				return cm.ProcessCommand(cmd)
			}
			root.SetArgs(append([]string{"upload", "from-folder"}, tc.args...))
			require.NoError(t, root.Execute())

			got, err := folder.Flags().GetInt("concurrent-tasks")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantOrigin, cm.GetFlagOrigin(folder, folder.Flags().Lookup("concurrent-tasks")))
		})
	}
}

func TestGetViperKeyUsesFlagOwner(t *testing.T) {
	root := &cobra.Command{Use: "immich-go"}
	upload := &cobra.Command{Use: "upload"}
	folder := &cobra.Command{Use: "from-folder"}
	root.AddCommand(upload)
	upload.AddCommand(folder)
	root.PersistentFlags().Int("concurrent-tasks", 5, "workers")
	upload.PersistentFlags().String("server", "", "server")
	folder.Flags().String("server", "", "local server")

	assert.Equal(t, "concurrent-tasks", getViperKey(folder, root.PersistentFlags().Lookup("concurrent-tasks")))
	assert.Equal(t, "upload.from-folder.server", getViperKey(folder, folder.Flags().Lookup("server")))
}

func TestGetFlagOrigin(t *testing.T) {
	cm := New()
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("test-flag", "default", "test flag")

	// Test default origin
	flag := cmd.Flags().Lookup("test-flag")
	origin := cm.GetFlagOrigin(cmd, flag)
	assert.Equal(t, OriginDefault, origin)

	// Test after processing with CLI value
	err := cmd.Flags().Set("test-flag", "cli-value")
	require.NoError(t, err)
	err = cm.ProcessCommand(cmd)
	require.NoError(t, err)
	origin = cm.GetFlagOrigin(cmd, flag)
	assert.Equal(t, OriginCLI, origin)
}

func TestSave(t *testing.T) {
	cm := New()
	err := cm.Init("")
	require.NoError(t, err)

	// Set some values
	cm.v.Set("test.key", "value")
	cm.v.Set("another", "value2")

	tempFile := filepath.Join(t.TempDir(), "test.toml")
	err = cm.Save(tempFile)
	assert.NoError(t, err)

	// Verify file was created and contains expected content
	content, err := os.ReadFile(tempFile)
	require.NoError(t, err)
	assert.Contains(t, string(content), "test")
	assert.Contains(t, string(content), "value")
}

func TestConfigurationManager_ProcessCommand_Idempotent(t *testing.T) {
	cm := New()
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("flag", "value", "")

	// First call
	err1 := cm.ProcessCommand(cmd)
	assert.NoError(t, err1)
	assert.True(t, cm.processed)

	// Second call should be idempotent
	err2 := cm.ProcessCommand(cmd)
	assert.NoError(t, err2)
	assert.True(t, cm.processed)
}
