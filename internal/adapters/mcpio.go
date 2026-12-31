package adapters

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const maxMCPFrameBytes = 1 << 20

type jsonRPCMessage map[string]interface{}

type mcpFrameTooLargeError struct {
	contentLength int
}

func (e *mcpFrameTooLargeError) Error() string {
	return fmt.Sprintf("content length %d exceeds limit %d", e.contentLength, maxMCPFrameBytes)
}

func readMCPFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	headerBytes := 0
	for {
		chunk, err := r.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		headerBytes += len(chunk)
		if headerBytes > 8192 {
			return nil, fmt.Errorf("MCP headers exceed size limit")
		}
		line := strings.TrimRight(string(chunk), "\r\n")
		if line == "" {
			break
		}

		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("invalid MCP header line %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			if contentLength != -1 {
				return nil, fmt.Errorf("duplicate Content-Length header")
			}
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return nil, fmt.Errorf("invalid content length: %w", err)
			}
			if n < 0 {
				return nil, fmt.Errorf("invalid negative Content-Length")
			}
			contentLength = n
		}
	}

	if contentLength < 0 {
		return nil, fmt.Errorf("missing Content-Length header")
	}
	if contentLength > maxMCPFrameBytes {
		return nil, &mcpFrameTooLargeError{contentLength: contentLength}
	}

	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func writeMCPFrame(w io.Writer, payload []byte) error {
	if len(payload) > maxMCPFrameBytes {
		return fmt.Errorf("content length %d exceeds limit %d", len(payload), maxMCPFrameBytes)
	}
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func decodeJSONRPC(payload []byte) (jsonRPCMessage, error) {
	var msg jsonRPCMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, fmt.Errorf("JSON-RPC message must be an object")
	}
	return msg, nil
}

func encodeJSONRPC(msg jsonRPCMessage) ([]byte, error) {
	return json.Marshal(msg)
}

func jsonRPCIDKey(id interface{}) string {
	if id == nil {
		return ""
	}
	data, err := json.Marshal(id)
	if err != nil {
		return fmt.Sprintf("%v", id)
	}
	return string(data)
}
