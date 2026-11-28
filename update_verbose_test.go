package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestUpdateCmd_VerboseFlagMapsToOptions(t *testing.T) {
	var got UpdateOptions
	cmd := newUpdateCmdWith(func(_ context.Context, opts UpdateOptions, _ UpdateLocations, _ io.Writer) error {
		got = opts
		return nil
	})
	cmd.SetArgs([]string{"--verbose"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, UpdateOptions{Verbose: true}) {
		t.Errorf("options = %+v, want only Verbose set", got)
	}
}

func TestUpdateCmd_VerboseFlagIsDocumentedInHelp(t *testing.T) {
	cmd := newUpdateCmdWith(func(context.Context, UpdateOptions, UpdateLocations, io.Writer) error { return nil })
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "--verbose") {
		t.Errorf("help does not document --verbose:\n%s", buf.String())
	}
}

func TestUpdate_VerboseLogsEachStepOfADryRun(t *testing.T) {
	e := newUpdaterEnv(t)
	const region = "north-america/us/vermont"
	e.load("valhalla", region, t0, t1) // upstream newer, so the preflight runs

	var lines []string
	deps := e.deps()
	deps.Logf = func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}

	if _, err := Update(context.Background(), deps, UpdateOptions{DryRun: true, Verbose: true}); err != nil {
		t.Fatal(err)
	}

	log := strings.Join(lines, "\n")
	for _, want := range []string{
		"checking service valhalla",
		"valhalla: loaded regions [" + region + "]",
		"valhalla/" + region + ": HEAD upstream",
		"valhalla/" + region + ": HEAD returned",
		"valhalla/" + region + ": reading PBF header",
		"valhalla/" + region + ": PBF header read",
		"running disk preflight",
		"preflight: statfs",
		"preflight done",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q; got:\n%s", want, log)
		}
	}
}

func TestUpdate_WithoutLoggerIsSilentAndSafe(t *testing.T) {
	e := newUpdaterEnv(t)
	e.load("valhalla", "north-america/us/vermont", t0, t1)
	deps := e.deps()
	deps.Logf = nil
	if _, err := Update(context.Background(), deps, UpdateOptions{DryRun: true}); err != nil {
		t.Fatal(err)
	}
}
