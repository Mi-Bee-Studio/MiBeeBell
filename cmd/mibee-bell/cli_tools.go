package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/mcp"
)

func cliServerToken(server, token *string) (string, string) {
	if *token == "" {
		*token = os.Getenv("MIBEEBELL_TOKEN")
	}
	base := strings.TrimRight(*server, "/")
	if base == "" {
		base = "http://127.0.0.1:9080"
	}
	return base, *token
}

// runNotify implements `mibee-bell notify --channel ops --title ... --body ...` (#129).
func runNotify(args []string) int {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:9080", "Bell base URL")
	token := fs.String("token", "", "management API token (or MIBEEBELL_TOKEN)")
	channelName := fs.String("channel", "", "target channel name")
	title := fs.String("title", "", "notification title")
	body := fs.String("body", "", "notification body")
	severity := fs.String("severity", "info", "info|warning|error|critical")
	lang := fs.String("lang", "zh-CN", "render language")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *channelName == "" || strings.TrimSpace(*title) == "" {
		fmt.Fprintln(os.Stderr, "usage: mibee-bell notify --channel <name> --title <title> [--body ...] [--severity info|warning|error|critical] [--server url --token t]")
		return 2
	}
	base, tok := cliServerToken(server, token)
	payload, _ := json.Marshal(map[string]string{"title": *title, "body": *body, "severity": *severity, "lang": *lang})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+"/api/v1/channels/"+url.PathEscape(*channelName)+"/notify", bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintln(os.Stderr, "notify:", err)
		return 1
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("X-Bell-Actor", "cli/notify")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "notify:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		fmt.Fprintf(os.Stderr, "notify failed (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(out)))
		return 1
	}
	fmt.Println(strings.TrimSpace(string(out)))
	return 0
}

// runImport implements `mibee-bell import <file> [--format auto] [--apply]` (#129):
// posts the file to the server importer and prints the readable report
// (including the unsupported items list).
func runImport(args []string) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:9080", "Bell base URL")
	token := fs.String("token", "", "management API token (or MIBEEBELL_TOKEN)")
	format := fs.String("format", "auto", "auto|channels|rules|alertmanager|oncall|opsgenie")
	apply := fs.Bool("apply", false, "apply the drafts (default: dry-run report)")
	dryRun := fs.Bool("dry-run", false, "explicit dry-run (default unless --apply)")
	_ = dryRun
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: mibee-bell import <file|-> [--format auto] [--apply] [--server url --token t]")
		return 2
	}
	var raw []byte
	var err error
	if fs.Arg(0) == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(fs.Arg(0))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		return 1
	}
	base, tok := cliServerToken(server, token)
	endpoint := base + "/api/v1/import?format=" + url.QueryEscape(*format)
	if *apply {
		endpoint += "&apply=1"
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		return 1
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("X-Bell-Actor", "cli/import")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		fmt.Fprintf(os.Stderr, "import failed (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(out)))
		return 1
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, out, "", "  ") == nil {
		fmt.Println(pretty.String())
	} else {
		fmt.Println(string(out))
	}
	return 0
}

// runCheckConfig validates a config file locally without starting the server.
func runCheckConfig(args []string) int {
	fs := flag.NewFlagSet("check-config", flag.ContinueOnError)
	path := fs.String("config", "config.yaml", "config file path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		*path = fs.Arg(0)
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "check-config:", err)
		return 1
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "check-config:", err)
		return 1
	}
	fmt.Printf("ok: %s\n", *path)
	return 0
}

// runMCP implements `mibee-bell mcp` — a stdio Model Context Protocol server
// exposing audited read/controlled tools (#129).
func runMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:9080", "Bell base URL")
	token := fs.String("token", "", "management API token (or MIBEEBELL_TOKEN)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	base, tok := cliServerToken(server, token)
	if tok == "" {
		fmt.Fprintln(os.Stderr, "mcp: --token or MIBEEBELL_TOKEN is required (single-admin token)")
		return 2
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	srv := mcp.New(base, tok, logger)
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mcp:", err)
		return 1
	}
	return 0
}
