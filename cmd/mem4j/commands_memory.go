package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
	"unicode/utf8"
)

// memoryCall is a memory command as a call to one of the server's tools. The
// server checks the input, so that every client gets the same rules.
type memoryCall struct {
	tool  string
	input any
	// prepare runs after the server settings are read and before the call.
	prepare func(stderr io.Writer) error
	// outFile receives the result instead of stdout.
	outFile string
}

func callTool(tool string, input any) (parsedCommand, error) {
	return parsedCommand{call: &memoryCall{tool: tool, input: input}}, nil
}

func (c *memoryCall) run(stdout, stderr io.Writer) error {
	serverURL, err := configuredServerURL()
	if err != nil {
		return err
	}
	server, err := openServer(serverURL)
	if err != nil {
		return err
	}
	if c.prepare != nil {
		if err := c.prepare(stderr); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := server.CallMemoryTool(ctx, c.tool, c.input)
	if err != nil {
		return err
	}
	if c.outFile != "" {
		if err := os.WriteFile(c.outFile, []byte(res.Text), 0o600); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "wrote %s\n", c.outFile)
		return err
	}
	out := stdout
	if res.IsNotice {
		out = stderr
	}
	_, err = io.WriteString(out, res.Text)
	return err
}

// optionalFlag returns nil for a flag that was not given, so that the server
// can tell it from an empty value.
func optionalFlag(fs *flag.FlagSet, name string, value *string) *string {
	if !flagProvided(fs, name) {
		return nil
	}
	return value
}

// textInput reads the text flag or -file, and returns nil when neither was given.
func textInput(fs *flag.FlagSet, textFlag, text, file string, stdin io.Reader) (*string, error) {
	hasText, hasFile := flagProvided(fs, textFlag), flagProvided(fs, "file")
	if hasText && hasFile {
		return nil, fmt.Errorf("specify only one of -%s or -file", textFlag)
	}
	if hasText {
		return &text, nil
	}
	if !hasFile {
		return nil, nil
	}
	var raw []byte
	var err error
	if file == "-" {
		raw, err = io.ReadAll(stdin)
	} else {
		raw, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("-file %s is not UTF-8 text", file)
	}
	content := string(raw)
	return &content, nil
}

func requiredTextInput(fs *flag.FlagSet, textFlag, text, file string, stdin io.Reader) (string, error) {
	given, err := textInput(fs, textFlag, text, file, stdin)
	if err != nil {
		return "", err
	}
	if given == nil {
		return "", fmt.Errorf("%s requires -%s or -file", fs.Name(), textFlag)
	}
	return *given, nil
}
