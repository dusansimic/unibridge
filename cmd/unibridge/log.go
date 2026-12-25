// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/logging"
)

const (
	logFormatFlag = "log-format"
	logLevelFlag  = "log-level"
	logFormatEnv  = "UNIBRIDGE_LOG_FORMAT"
	logLevelEnv   = "UNIBRIDGE_LOG_LEVEL"
)

// logs is the log output of the process. main makes it the default of slog and of the log package one time. Only its
// settings change after that.
var logs = logging.New(os.Stderr)

// startLogging runs before all commands. It uses the flags and the environment variables that are correct, so that
// also the error about a bad flag has the right format. A wrong value is an error later, in parseFlags.
func startLogging(args []string) {
	slog.SetDefault(slog.New(logs.Handler()))
	log.SetFlags(0)
	log.SetOutput(logs.StdWriter())
	logs.AddEnv(os.Environ())
	_ = configureLog(scanFlag(args, logFormatFlag), scanFlag(args, logLevelFlag), config.Log{})
}

// configureLog sets the format and the level. The order is: flag, environment variable, config, default. An empty value
// counts as not set. A value that is not correct gives an error, and the next one in the order is used.
func configureLog(format, level string, cfg config.Log) error {
	var errs []error
	var f logging.Format
	for _, s := range []struct{ from, value string }{
		{"--" + logFormatFlag, format}, {logFormatEnv, os.Getenv(logFormatEnv)}, {"log.format", cfg.Format},
	} {
		if s.value == "" {
			continue
		}
		v, err := logging.ParseFormat(s.value)
		if err == nil {
			f = v
			break
		}
		errs = append(errs, fmt.Errorf("%s: %w", s.from, err))
	}
	lv := slog.LevelInfo
	for _, s := range []struct{ from, value string }{
		{"--" + logLevelFlag, level}, {logLevelEnv, os.Getenv(logLevelEnv)}, {"log.level", cfg.Level},
	} {
		if s.value == "" {
			continue
		}
		v, err := logging.ParseLevel(s.value)
		if err == nil {
			lv = v
			break
		}
		errs = append(errs, fmt.Errorf("%s: %w", s.from, err))
	}
	logs.SetFormat(f)
	logs.SetLevel(lv)
	return errors.Join(errs...)
}

// scanFlag finds the value of a flag in arguments that are not parsed yet.
func scanFlag(args []string, name string) string {
	value := ""
	for i, a := range args {
		k, v, ok := strings.Cut(a, "=")
		switch {
		case k != "-"+name && k != "--"+name:
		case ok:
			value = v
		case i+1 < len(args):
			value = args[i+1]
		}
	}
	return value
}

// newFlagSet returns a flag set with the log flags. Parse it with parseFlags or loadConfig.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // the caller logs the error
	fs.String(logFormatFlag, "", "log format: json or text (default: text on a terminal, json for everything else)")
	fs.String(logLevelFlag, "", "log level: debug, info, warn or error (default: info)")
	return fs
}

// parseFlags parses the flags and applies the log flags. For -h it returns flag.ErrHelp after it has printed the help.
func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stdout)
			fs.Usage()
		}
		return err
	}
	return applyLogFlags(fs, config.Log{})
}

func applyLogFlags(fs *flag.FlagSet, cfg config.Log) error {
	return configureLog(fs.Lookup(logFormatFlag).Value.String(), fs.Lookup(logLevelFlag).Value.String(), cfg)
}

// loadConfig parses the flags, reads the config and applies its log settings.
func loadConfig(fs *flag.FlagSet, configPath *string, args []string) (*config.Config, error) {
	if err := parseFlags(fs, args); err != nil {
		return nil, err
	}
	if *configPath == "" {
		return nil, errors.New("--config is required")
	}
	data, err := config.Read(*configPath)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Parse(data, os.LookupEnv)
	if err != nil {
		_ = applyLogFlags(fs, config.PeekLog(data)) // the flags are correct, see parseFlags
		return nil, err
	}
	logs.AddSecrets(cfg.Secrets(os.LookupEnv)...)
	return cfg, applyLogFlags(fs, cfg.Log)
}
