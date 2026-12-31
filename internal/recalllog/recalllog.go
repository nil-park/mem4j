// Package recalllog defines the recall records in Cloud Logging. The server
// writes them and the web viewer reads them.
package recalllog

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Messages of the three records.
const (
	Query    = "query"
	Decision = "decision"
	Inject   = "inject"
)

var idPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// NewID returns a random ID that ties the records of one hook run together.
func NewID() string { return rand.Text() }

func ValidID(id string) bool { return idPattern.MatchString(id) }

// Tokens leaves cached input out of Input.
type Tokens struct {
	Input     int `json:"input"`
	CacheRead int `json:"cacheRead"`
	Output    int `json:"output"`
}

// Body holds every field that reveals memories or prompts.
type Body struct {
	Error    string   `json:"error,omitempty"`
	Entities []string `json:"entities,omitempty"`
	Terms    []string `json:"terms,omitempty"`
	Kept     []Memory `json:"kept,omitempty"`
	Dropped  []Memory `json:"dropped,omitempty"`
	Text     string   `json:"text,omitempty"`
}

type Memory struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// Score is nil when the decision model did not score the memory.
	Score *float64 `json:"score,omitempty"`
}

const keyBytes = 32

// Cipher encrypts bodies with AES-256-GCM.
type Cipher struct{ aead cipher.AEAD }

// ReadCipher reads a file that holds 32 random bytes in base64.
func ReadCipher(path string) (*Cipher, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read recall log key: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != keyBytes {
		return nil, fmt.Errorf("recall log key in %s must be %d bytes in base64", path, keyBytes)
	}
	return NewCipher(key)
}

func NewCipher(key []byte) (*Cipher, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create recall log cipher: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("create recall log cipher: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// additionalData makes a body unreadable in any other record.
func additionalData(message, recallID string) []byte {
	return []byte(message + "\n" + recallID)
}

func (c *Cipher) Seal(message, recallID string, body Body) (string, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	if err := errors.Join(enc.Encode(body), zw.Close()); err != nil {
		return "", fmt.Errorf("encode recall log body: %w", err)
	}
	return base64.StdEncoding.EncodeToString(c.aead.Seal(nil, nil, buf.Bytes(), additionalData(message, recallID))), nil
}

func (c *Cipher) Open(message, recallID, sealed string) (Body, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return Body{}, fmt.Errorf("decode recall log body: %w", err)
	}
	plain, err := c.aead.Open(nil, nil, raw, additionalData(message, recallID))
	if err != nil {
		return Body{}, fmt.Errorf("decrypt recall log body: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return Body{}, fmt.Errorf("decompress recall log body: %w", err)
	}
	text, err := io.ReadAll(zr)
	if err != nil {
		return Body{}, fmt.Errorf("decompress recall log body: %w", err)
	}
	var body Body
	if err := json.Unmarshal(text, &body); err != nil {
		return Body{}, fmt.Errorf("decode recall log body: %w", err)
	}
	return body, nil
}
