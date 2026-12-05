package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/phsym/console-slog"
	slogmulti "github.com/samber/slog-multi"
	"github.com/simulot/immich-go/immich/httptrace"
	"github.com/simulot/immich-go/internal/fshelper/debugfiles"
	"github.com/simulot/immich-go/internal/loghelper"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const logTimestampLayout = "immich-go_2006-01-02_15-04-05"

type Log struct {
	Type  string `mapstructure:"type" json:"type" toml:"type" yaml:"type"`     // Log format : text|json
	File  string `mapstructure:"file" json:"file" toml:"file" yaml:"file"`     // Log file name
	Dir   string `mapstructure:"dir" json:"dir" toml:"dir" yaml:"dir"`         // Directory for generated log files
	Level string `mapstructure:"level" json:"level" toml:"level" yaml:"level"` // Indicate the log level (string)

	*slog.Logger             // Logger
	sLevel        slog.Level // the log level value
	mainWriter    io.Writer  // the log writer to file
	consoleWriter io.Writer

	apiTracer      *httptrace.Tracer
	apiTraceWriter *os.File
	apiTraceName   string
}

func (log *Log) RegisterFlags(flags *pflag.FlagSet) {
	flags.StringVar(&log.Level, "log-level", "INFO", "Log level (DEBUG|INFO|WARN|ERROR), default INFO")
	flags.StringVarP(&log.File, "log-file", "l", "", "Write log messages into the file")
	flags.StringVar(&log.Dir, "log-dir", "", "Write a new timestamped log file in this directory (ignored with --log-file)")
	flags.StringVar(&log.Type, "log-type", "text", "Log formatted  as text of JSON file")
}

// DefaultLogFile returns the default log file path.
func DefaultLogFile() string {
	name := time.Now().Format(logTimestampLayout) + ".log"
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return name
	}
	return filepath.Join(cacheDir, "immich-go", name)
}

func (log *Log) OpenLogFile() error {
	if log.mainWriter != nil {
		return nil
	}
	if err := log.sLevel.UnmarshalText([]byte(strings.ToUpper(log.Level))); err != nil {
		return err
	}

	path := log.File
	if path == "" && log.Dir == "" {
		path = DefaultLogFile()
	}
	dir := log.Dir
	if path != "" {
		dir = filepath.Dir(path)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	var w *os.File
	var err error
	if path == "" {
		w, err = os.CreateTemp(dir, time.Now().Format(logTimestampLayout)+"-*.log")
	} else {
		w, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o664)
	}
	if err != nil {
		return err
	}

	log.File = w.Name()
	log.Message("Log file: %s", log.File)
	log.setHandlers(w, nil)
	loghelper.SetGlobalLogger(log.Logger)
	return nil
}

func (log *Log) Open(ctx context.Context, cmd *cobra.Command, app *Application) error {
	for c := cmd; c != nil; c = c.Parent() {
		// no log, nor banner for those commands
		switch c.Name() {
		case "version", "completion":
			return nil
		}
		if cmd.Flags().Changed("--help") {
			return nil
		}
	}

	fmt.Println(Banner())
	err := log.OpenLogFile()
	if err != nil {
		return err
	}
	// List flags
	log.Info(GetVersion())

	// Log configuration file if used
	if configFile := app.Config.GetConfigFile(); configFile != "" {
		log.Info("", "Configuration file", configFile)
	} else {
		log.Info("", "Configuration file", "none (using defaults)")
	}

	log.Info("Running environment:", "architecture", runtime.GOARCH, "os", runtime.GOOS)

	cmdStack := []string{cmd.Name()}
	for c := cmd.Parent(); c != nil; c = c.Parent() {
		cmdStack = append([]string{c.Name()}, cmdStack...)
	}

	log.Info(fmt.Sprintf("Command: %s", strings.Join(cmdStack, " ")))
	log.Info("Flags:")
	visitFlags := func(flag *pflag.Flag) {
		origin := app.Config.GetFlagOrigin(cmd, flag)
		val := flag.Value.String()
		if strings.Contains(flag.Name, "api-key") && len(val) > 4 {
			val = strings.Repeat("*", len(val)-4) + val[len(val)-4:]
		}
		log.Info("", "--"+flag.Name, val, "origin", origin)
	}
	cmd.Flags().VisitAll(visitFlags)
	cmd.PersistentFlags().VisitAll(visitFlags)

	// List arguments
	log.Info("Arguments:")
	for _, arg := range cmd.Flags().Args() {
		log.Info(fmt.Sprintf("  %q", arg))
	}
	if log.sLevel == slog.LevelDebug {
		debugfiles.EnableTrackFiles(log.Logger)
	}

	return nil
}

/*
func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.LevelKey {
		level := a.Value.Any().(slog.Level)
		a.Value = slog.StringValue(fmt.Sprintf("%-7s", level.String()))
	}
	return a
}
*/

func (log *Log) setHandlers(file, con io.Writer) {
	handlers := []slog.Handler{}

	log.mainWriter = file
	if log.Type == "JSON" {
		handlers = append(handlers, slog.NewJSONHandler(log.mainWriter, &slog.HandlerOptions{
			Level: log.sLevel,
		}))
	} else {
		handlers = append(handlers, console.NewHandler(log.mainWriter, &console.HandlerOptions{
			// ReplaceAttr: replaceAttr,
			Level:      log.sLevel,
			TimeFormat: time.DateTime,
			NoColor:    true,
			Theme:      console.NewDefaultTheme(),
		}))
	}

	log.consoleWriter = con
	if log.consoleWriter != nil {
		handlers = append(handlers, console.NewHandler(log.consoleWriter, &console.HandlerOptions{
			// ReplaceAttr: replaceAttr,
			Level:      log.sLevel,
			TimeFormat: time.DateTime,
			NoColor:    false,
			Theme:      console.NewDefaultTheme(),
		}))
	}

	log.Logger = slog.New(NewFilteredHandler(slogmulti.Fanout(handlers...)))
}

func (log *Log) SetLogWriter(w io.Writer) *slog.Logger {
	log.setHandlers(log.mainWriter, w)
	return log.Logger
}

func (log *Log) Message(msg string, values ...any) {
	s := fmt.Sprintf(msg, values...)
	fmt.Println(s)
	if log.Logger != nil {
		log.Info(s)
	}
}

func (log *Log) Close(ctx context.Context, cmd *cobra.Command, app *Application) error {
	if cmd.Name() == "version" {
		// No log for version command
		return nil
	}
	debugfiles.ReportTrackedFiles()
	if log.File != "" {
		log.Message("Check the log file: %s", log.File)
	}
	if log.apiTraceWriter != nil {
		log.apiTracer.Close()
		log.Message("Check the API-TRACE file: %s", log.apiTraceName)
		log.apiTraceWriter.Close()
	}

	if closer, ok := log.mainWriter.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

func (log *Log) GetSLog() *slog.Logger {
	return log.Logger
}

func (log *Log) OpenAPITrace() error {
	if log.apiTraceWriter == nil {
		var err error
		log.apiTraceName = strings.TrimSuffix(log.File, path.Ext(log.File)) + ".trace.log"
		log.apiTraceWriter, err = os.OpenFile(log.apiTraceName, os.O_CREATE|os.O_WRONLY, 0o664)
		if err != nil {
			return err
		}
		log.Message("Check the API-TRACE file: %s", log.apiTraceName)
		log.apiTracer = httptrace.NewTracer(log.apiTraceWriter)
	}
	return nil
}

func (log *Log) APITracer() *httptrace.Tracer {
	return log.apiTracer
}

// FilteredHandler filterslog messages and filters out context canceled errors
// if err, ok := a.Value.Any().(error); ok {
// if errors.Is(err, context.Canceled) {
type FilteredHandler struct {
	handler slog.Handler
}

var _ slog.Handler = (*FilteredHandler)(nil)

func NewFilteredHandler(handler slog.Handler) slog.Handler {
	return &FilteredHandler{
		handler: handler,
	}
}

func (h *FilteredHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.handler.Enabled(ctx, level)
}

func (h *FilteredHandler) Handle(ctx context.Context, r slog.Record) error {
	// When error level is Error or more serious
	if r.Level >= slog.LevelError {
		keepMe := true
		// parses the attributes
		r.Attrs(func(a slog.Attr) bool {
			if err, ok := a.Value.Any().(error); ok {
				if errors.Is(err, context.Canceled) {
					keepMe = false
					return false
				}
			}
			return true
		})
		if !keepMe {
			return nil
		}
	}
	// Otherwise, log the message
	return h.handler.Handle(ctx, r)
}

func (h *FilteredHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &FilteredHandler{handler: h.handler.WithAttrs(attrs)}
}

func (h *FilteredHandler) WithGroup(name string) slog.Handler {
	return &FilteredHandler{handler: h.handler.WithGroup(name)}
}
