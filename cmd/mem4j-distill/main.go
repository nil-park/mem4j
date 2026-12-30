// Command mem4j-distill distills a saved conversation in trial mode and writes
// what it would have changed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/localfile"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	serverURLEnv   = "MEM4J_SERVER_URL"
	fileSuffix     = ".jsonl.gz"
	runDirTimeForm = "20060102T150405.000Z" // Windows does not allow colons in names.
)

type options struct {
	file, out, model, effort string
	workDirs                 []string
	first, last              int
}

func main() {
	var o options
	flag.StringVar(&o.file, "conversation", "", "saved conversation, as <harness>/<session ID>"+fileSuffix)
	flag.Func("work-dir", "work directory of the session (repeatable)", func(dir string) error {
		o.workDirs = append(o.workDirs, dir)
		return nil
	})
	flag.IntVar(&o.first, "from", 1, "first prompt to distill")
	flag.IntVar(&o.last, "to", 0, "last prompt to distill (default the last one)")
	flag.StringVar(&o.out, "out", "", "directory for the records")
	flag.StringVar(&o.model, "model", query.SIWCModel, "model")
	flag.StringVar(&o.effort, "effort", "high", "reasoning effort")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o); err != nil {
		fmt.Fprintln(os.Stderr, "mem4j-distill:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	if o.file == "" || o.out == "" || len(o.workDirs) == 0 || flag.NArg() > 0 {
		return errors.New("-conversation, -work-dir, and -out are required, and no other arguments are allowed")
	}
	conv, err := readConversation(o.file)
	if err != nil {
		return err
	}
	conv.WorkDirs = o.workDirs
	if o.last == 0 && len(conv.Items) > 0 {
		o.last = conv.Items[len(conv.Items)-1].Prompt
	}
	apiKeyPath, err := remote.DefaultAPIKeyPath()
	if err != nil {
		return err
	}
	server, err := remote.NewClient(os.Getenv(serverURLEnv), apiKeyPath)
	if err != nil {
		return fmt.Errorf("%w (set %s)", err, serverURLEnv)
	}
	d := &distill.Distiller{
		Memory:  server,
		Respond: distill.NewChatGPTResponder(siwc.NewClientWithStore(nil), server.AccessToken),
		Model:   o.model,
		Effort:  o.effort,
		Save:    func(r distill.Run) error { return save(o.out, r, conv.Items) },
	}
	return d.Trial(ctx, conv, o.first, o.last)
}

func readConversation(path string) (distill.Conversation, error) {
	sessionID, ok := strings.CutSuffix(filepath.Base(path), fileSuffix)
	harness := conversation.Harness(filepath.Base(filepath.Dir(path)))
	if !ok || !harness.Valid() {
		return distill.Conversation{}, fmt.Errorf("%s is not named <harness>/<session ID>%s", path, fileSuffix)
	}
	f, err := os.Open(path)
	if err != nil {
		return distill.Conversation{}, err
	}
	defer f.Close()
	items, err := conversation.Decode(f)
	return distill.Conversation{Harness: harness, SessionID: sessionID, Items: items}, err
}

// save writes the report only at the end, because it is made from the record.
func save(out string, r distill.Run, items []conversation.Item) error {
	dir := filepath.Join(out, string(r.Harness), r.SessionID, r.StartedAt.Format(runDirTimeForm))
	if err := localfile.WriteJSONAtomic(filepath.Join(dir, "run.json"), "run-*.tmp", r); err != nil {
		return fmt.Errorf("save run.json: %w", err)
	}
	if r.Status == distill.StatusRunning {
		return nil
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.Markdown(items)), 0o600); err != nil {
		return fmt.Errorf("save report.md: %w", err)
	}
	fmt.Printf("%s: %s, %d changes, about $%.3f\n", dir, r.Status, len(r.Changes()), r.CostUSD)
	return nil
}
