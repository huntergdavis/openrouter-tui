package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	interval := flag.Duration("interval", 60*time.Second, "how often to poll OpenRouter")
	dataPath := flag.String("data", DefaultDataPath(), "path to the local history file")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `ortop — a read-only OpenRouter cost/credits monitor (TUI)

Usage:
  ortop [flags]

Environment:
  OPENROUTER_API_KEY            inference key, used for /key (label, limits, rate)
  OPENROUTER_PROVISIONING_KEY  provisioning key, used for /credits (account balance)

At least one must be set. Set the provisioning key to see your true account
balance; with only the inference key, charts track that key's own usage.

Flags:
`)
		flag.PrintDefaults()
	}
	flag.Parse()

	apiKey := os.Getenv("OPENROUTER_API_KEY")
	provKey := os.Getenv("OPENROUTER_PROVISIONING_KEY")
	if apiKey == "" && provKey == "" {
		fmt.Fprintln(os.Stderr, "error: set OPENROUTER_API_KEY and/or OPENROUTER_PROVISIONING_KEY")
		flag.Usage()
		os.Exit(2)
	}

	store, err := OpenStore(*dataPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: opening history %s: %v\n", *dataPath, err)
		os.Exit(1)
	}

	client := NewClient(apiKey, provKey)
	p := tea.NewProgram(newModel(client, store, *interval), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
