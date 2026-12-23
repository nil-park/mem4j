package siwc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

func parseResponsesSSE(r io.Reader, requestID string) (ResponsesResult, error) {
	reader := bufio.NewReader(r)
	var eventName string
	var dataLines []string
	var textBuf strings.Builder
	var result ResponsesResult
	completed := false

	dispatch := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		data := strings.Join(dataLines, "\n")
		curEvent := eventName
		eventName = ""
		dataLines = nil
		if data == "[DONE]" {
			return nil
		}
		done, err := handleResponsesEvent(curEvent, []byte(data), requestID, &textBuf, &result)
		if err != nil {
			return err
		}
		if done {
			completed = true
		}
		return nil
	}

	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if err := dispatch(); err != nil {
				return ResponsesResult{}, err
			}
			if completed {
				if textBuf.Len() > 0 {
					result.Text = textBuf.String()
				}
				return result, nil
			}
		} else if !strings.HasPrefix(line, ":") {
			field, val, ok := strings.Cut(line, ":")
			if ok {
				val = strings.TrimPrefix(val, " ")
			}
			switch field {
			case "event":
				eventName = val
			case "data":
				dataLines = append(dataLines, val)
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if err := dispatch(); err != nil {
					return ResponsesResult{}, err
				}
				if completed {
					if textBuf.Len() > 0 {
						result.Text = textBuf.String()
					}
					return result, nil
				}
				return ResponsesResult{}, &responsesError{
					eventType: "truncated",
					code:      "missing_response_completed",
					requestID: requestID,
				}
			}
			return ResponsesResult{}, fmt.Errorf("read responses stream: %w", readErr)
		}
	}
}

type sseEventPayload struct {
	Type  string `json:"type"`
	Delta string `json:"delta"`
	Code  string `json:"code"`
	Param string `json:"param"`
	Error *struct {
		Code  string `json:"code"`
		Param string `json:"param"`
	} `json:"error"`
	Response *struct {
		Model  string `json:"model"`
		Output []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage *struct {
			InputTokens        int `json:"input_tokens"`
			InputTokensDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Code  string `json:"code"`
			Param string `json:"param"`
		} `json:"error"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
	} `json:"response"`
}

func handleResponsesEvent(sseEvent string, data []byte, requestID string, textBuf *strings.Builder, result *ResponsesResult) (bool, error) {
	var ev sseEventPayload
	if err := json.Unmarshal(data, &ev); err != nil {
		return false, nil
	}
	evType := ev.Type
	if evType == "" {
		evType = sseEvent
	}
	switch evType {
	case "response.output_text.delta":
		textBuf.WriteString(ev.Delta)
	case "response.completed":
		if ev.Response != nil {
			result.Model = ev.Response.Model
			if ev.Response.Usage != nil {
				u := ev.Response.Usage
				result.Usage = ResponsesUsage{
					InputTokens:  u.InputTokens,
					OutputTokens: u.OutputTokens,
				}
				if u.InputTokensDetails != nil {
					result.Usage.CachedTokens = u.InputTokensDetails.CachedTokens
				}
			}
			if textBuf.Len() == 0 {
				for _, item := range ev.Response.Output {
					for _, part := range item.Content {
						if part.Type == "output_text" {
							textBuf.WriteString(part.Text)
						}
					}
				}
			}
		}
		return true, nil
	case "response.failed":
		code, param := "unknown_error", ""
		if ev.Response != nil && ev.Response.Error != nil {
			if c := sanitizeErrorCode(ev.Response.Error.Code); c != "" {
				code = c
			}
			param = sanitizeErrorCode(ev.Response.Error.Param)
		}
		return false, &responsesError{eventType: evType, code: code, param: param, requestID: requestID}
	case "response.incomplete":
		code := "incomplete"
		if ev.Response != nil && ev.Response.IncompleteDetails != nil {
			if r := sanitizeErrorCode(ev.Response.IncompleteDetails.Reason); r != "" {
				code = r
			}
		}
		return false, &responsesError{eventType: evType, code: code, requestID: requestID}
	case "error":
		code, param := "unknown_error", ""
		if ev.Error != nil {
			if c := sanitizeErrorCode(ev.Error.Code); c != "" {
				code = c
			}
			param = sanitizeErrorCode(ev.Error.Param)
		} else {
			if c := sanitizeErrorCode(ev.Code); c != "" {
				code = c
			}
			param = sanitizeErrorCode(ev.Param)
		}
		return false, &responsesError{eventType: evType, code: code, param: param, requestID: requestID}
	}
	return false, nil
}
