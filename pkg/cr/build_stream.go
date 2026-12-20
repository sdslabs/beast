package cr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Docker can report a failed build inside a successful HTTP response.
// Reject it before looking up a tag that may still point at an older build.
func checkBuildStream(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var event struct {
			Error  string `json:"error"`
			Detail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		err := dec.Decode(&event)
		if err == io.EOF && dec.InputOffset() != 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("decode Docker build output: %w", err)
		}
		if event.Error != "" {
			return errors.New(event.Error)
		}
		if event.Detail.Message != "" {
			return errors.New(event.Detail.Message)
		}
	}
}
