package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
)

const (
	// Claude Code can write the last answer after the Stop hook starts.
	transcriptFlushDelay = 2 * time.Second
	uploadTimeout        = 100 * time.Second // longer than the server allows itself
)

type uploadJob struct {
	harness        conversation.Harness
	sessionID      string
	transcriptPath string
	workDirs       []string
	turn           int // 0 when the hook does not know it
	configPath     string
	logPath        string
}

type uploadDeps struct {
	saveConversation func(ctx context.Context, serverURL string, in remote.SaveConversationRequest) (remote.SaveConversationResponse, error)
	saveInjections   func(ctx context.Context, serverURL string, in remote.SaveInjectionsRequest) error
}

func defaultUploadDeps() uploadDeps {
	return uploadDeps{saveConversation: saveConversationOnServer, saveInjections: saveInjectionsOnServer}
}

func saveConversationOnServer(ctx context.Context, serverURL string, in remote.SaveConversationRequest) (remote.SaveConversationResponse, error) {
	server, err := openServer(serverURL)
	if err != nil {
		return remote.SaveConversationResponse{}, err
	}
	return server.SaveConversation(ctx, in)
}

func saveInjectionsOnServer(ctx context.Context, serverURL string, in remote.SaveInjectionsRequest) error {
	server, err := openServer(serverURL)
	if err != nil {
		return err
	}
	return server.SaveInjections(ctx, in)
}

func (j uploadJob) args() []string {
	args := []string{"hook", "conversation-upload", "-harness", string(j.harness), "-session", j.sessionID, "-transcript", j.transcriptPath, "-turn", strconv.Itoa(j.turn)}
	if j.configPath != "" {
		args = append(args, "-config", j.configPath)
	}
	if j.logPath != "" {
		args = append(args, "-log", j.logPath)
	}
	return append(append(args, "--"), j.workDirs...)
}

// startConversationUpload is a variable so that hook tests do not start processes.
var startConversationUpload = func(j uploadJob) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	cmd := exec.Command(exe, j.args()...)
	configureDetachedProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start conversation upload: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func logWorkerError(entry *hookLogEntry, stderr io.Writer, err error) {
	entry.Status = "error"
	appendEntryError(entry, err)
	fmt.Fprintln(stderr, "mem4j hook:", err)
}

func launchConversationUpload(j uploadJob, entry *hookLogEntry, stderr io.Writer) {
	if j.transcriptPath == "" {
		return
	}
	if err := startConversationUpload(j); err != nil {
		logWorkerError(entry, stderr, err)
	}
}

func parseUploadStopHook(action string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := flag.NewFlagSet("hook "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		exec: func(stdout, stderr io.Writer) error {
			runUploadStopHook(action, *cfgPath, *logPath, stdin, stdout, stderr)
			return nil
		},
	}, nil
}

func runUploadStopHook(action, configPath, logPath string, stdin io.Reader, stdout, stderr io.Writer) {
	start := time.Now()
	entry := hookLogEntry{Event: action, Status: "ok"}
	job := uploadJob{harness: conversation.Codex, configPath: configPath, logPath: logPath}
	output := "{}\n"
	if action == "agy-stop" {
		job.harness = conversation.Agy
		output = `{"decision":"stop"}` + "\n" // agy requires a decision.
	}
	defer func() {
		_, _ = io.WriteString(stdout, output)
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(logPath, job.sessionID, entry)
	}()

	subagent, err := decodeUploadStopInput(stdin, &job)
	if err != nil {
		entry.Status = "error"
		appendEntryError(&entry, fmt.Errorf("decode stdin: %w", err))
		fmt.Fprintln(stderr, "mem4j hook:", entry.Error)
		return
	}
	switch {
	case job.sessionID == "":
		entry.Status, entry.Reason = "skipped", "no_session_id"
	case subagent:
		entry.Status, entry.Reason = "skipped", nonUserPromptReasonSubagent
	case !loadHookConfigBestEffort(configPath).autoMemoryEnabledFor(job.workDirs):
		entry.Status, entry.Reason = "skipped", "memory_disabled"
	default:
		launchConversationUpload(job, &entry, stderr)
	}
}

func decodeUploadStopInput(stdin io.Reader, job *uploadJob) (subagent bool, err error) {
	if job.harness == conversation.Agy {
		var in agyPreInvocationInput
		if err := json.NewDecoder(stdin).Decode(&in); err != nil {
			return false, err
		}
		job.sessionID, job.transcriptPath, job.workDirs = in.ConversationID, in.TranscriptPath, in.WorkspacePaths
		return in.RootConversationID != "" && in.RootConversationID != in.ConversationID, nil
	}
	var in struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		Cwd            string `json:"cwd"`
	}
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return false, err
	}
	job.sessionID, job.transcriptPath = in.SessionID, in.TranscriptPath
	if in.Cwd != "" {
		job.workDirs = []string{in.Cwd}
	}
	return false, nil
}

func parseConversationUploadHook(args []string) (parsedCommand, error) {
	fs := flag.NewFlagSet("hook conversation-upload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	harness := fs.String("harness", "", "claude, codex, or agy")
	session := fs.String("session", "", "session ID")
	transcript := fs.String("transcript", "", "transcript file that the harness reported")
	turn := fs.Int("turn", 0, "turn number for the log")
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	if err := fs.Parse(args); err != nil {
		return parsedCommand{}, err
	}
	job := uploadJob{
		harness: conversation.Harness(*harness), sessionID: *session, transcriptPath: *transcript,
		workDirs: fs.Args(), turn: *turn, configPath: *cfgPath, logPath: *logPath,
	}
	if !job.harness.Valid() || job.sessionID == "" || job.transcriptPath == "" {
		return parsedCommand{}, errors.New("usage: mem4j hook conversation-upload -harness <claude|codex|agy> -session <id> -transcript <file> [-- <work directory>...]")
	}
	return parsedCommand{
		exec: func(_, stderr io.Writer) error {
			time.Sleep(transcriptFlushDelay)
			runConversationUpload(job, stderr, defaultUploadDeps())
			return nil
		},
	}, nil
}

func runConversationUpload(job uploadJob, stderr io.Writer, deps uploadDeps) {
	start := time.Now()
	entry := hookLogEntry{Event: "conversation-upload", Turn: job.turn, Status: "ok"}
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(job.logPath, job.sessionID, entry)
	}()
	if err := uploadConversation(job, start, &entry, deps); err != nil {
		logWorkerError(&entry, stderr, err)
	}
}

func uploadConversation(job uploadJob, readAt time.Time, entry *hookLogEntry, deps uploadDeps) error {
	cfg, err := loadHookConfig(job.configPath)
	if err != nil {
		return err
	}
	if !cfg.autoMemoryEnabledFor(job.workDirs) {
		entry.Status, entry.Reason = "skipped", "memory_disabled"
		return nil
	}
	conv, err := extractConversation(job.harness, job.transcriptPath)
	if errors.Is(err, errSubagentTranscript) {
		entry.Status, entry.Reason = "skipped", nonUserPromptReasonSubagent
		return nil
	}
	if err != nil {
		return fmt.Errorf("extract conversation: %w", err)
	}
	entry.Prompts = conv.Prompts
	if conv.Prompts == 0 {
		entry.Status, entry.Reason = "skipped", "no_prompts"
		return nil
	}
	data, err := conv.Encode()
	if err != nil {
		return err
	}
	entry.UploadBytes = len(data)
	ctx, cancel := context.WithTimeout(context.Background(), uploadTimeout)
	defer cancel()
	out, err := deps.saveConversation(ctx, cfg.ServerURL, remote.SaveConversationRequest{
		Harness: job.harness, SessionID: job.sessionID, ReadAt: readAt, Prompts: conv.Prompts,
		RulesVersion: conversation.RulesVersion, WorkDirs: job.workDirs, Data: data,
	})
	if err != nil {
		return fmt.Errorf("upload conversation: %w", err)
	}
	if out.Outdated {
		entry.Status, entry.Reason = "skipped", "outdated"
	}
	if err := sendInjections(ctx, cfg.ServerURL, job, conv.Items, entry, deps); err != nil {
		return fmt.Errorf("send injections: %w", err)
	}
	return nil
}
