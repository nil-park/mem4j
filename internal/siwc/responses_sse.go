package siwc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

func parseResponsesSSE(r io.Reader, requestID string) (ResponsesResult, error) {
	reader := bufio.NewReader(r)
	var eventName string
	var dataLines []string
	var textBuf strings.Builder
	items := map[int]OutputItem{} // by position in the response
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
		done, err := handleResponsesEvent(curEvent, []byte(data), requestID, &textBuf, items, &result)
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

const outputItemDone = "response.output_item.done"

type sseEventPayload struct {
	Type        string      `json:"type"`
	Delta       string      `json:"delta"`
	OutputIndex int         `json:"output_index"`
	Item        *OutputItem `json:"item"`
	Code        string      `json:"code"`
	Param       string      `json:"param"`
	Error       *struct {
		Code  string `json:"code"`
		Param string `json:"param"`
	} `json:"error"`
	Response *struct {
		Model  string       `json:"model"`
		Output []OutputItem `json:"output"`
		Usage  *struct {
			InputTokens        int `json:"input_tokens"`
			InputTokensDetails *struct {
				CachedTokens     int `json:"cached_tokens"`
				CacheWriteTokens int `json:"cache_write_tokens"`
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

func handleResponsesEvent(sseEvent string, data []byte, requestID string, textBuf *strings.Builder, items map[int]OutputItem, result *ResponsesResult) (bool, error) {
	var ev sseEventPayload
	if err := json.Unmarshal(data, &ev); err != nil {
		// Fields before the invalid one are still decoded.
		if sseEvent == outputItemDone || ev.Type == outputItemDone {
			return false, &responsesError{eventType: outputItemDone, code: "invalid_item", requestID: requestID}
		}
		return false, nil
	}
	evType := ev.Type
	if evType == "" {
		evType = sseEvent
	}
	switch evType {
	case "response.output_text.delta":
		textBuf.WriteString(ev.Delta)
	case outputItemDone:
		if ev.Item == nil || ev.Item.Type == "" {
			return false, &responsesError{eventType: evType, code: "invalid_item", requestID: requestID}
		}
		items[ev.OutputIndex] = *ev.Item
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
					result.Usage.CacheWriteTokens = u.InputTokensDetails.CacheWriteTokens
				}
			}
			result.Output = ev.Response.Output
			if textBuf.Len() == 0 {
				for _, item := range ev.Response.Output {
					textBuf.WriteString(item.text())
				}
			}
		}
		if len(items) >= len(result.Output) {
			result.Output = nil
			for _, index := range slices.Sorted(maps.Keys(items)) {
				result.Output = append(result.Output, items[index])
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
