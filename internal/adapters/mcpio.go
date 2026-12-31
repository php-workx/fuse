package adapters

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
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
	frame := fmt.Appendf(make([]byte, 0, len(payload)+40), "Content-Length: %d\r\n\r\n", len(payload))
	frame = append(frame, payload...)
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return err
}

func decodeJSONRPC(payload []byte) (jsonRPCMessage, error) {
	return decodeJSONObject(payload)
}

// Decode exact JSON numbers and reject duplicate keys at any nesting level,
// so classification and the original forwarded bytes cannot disagree.
func decodeJSONObject(payload []byte) (map[string]interface{}, error) {
	if !utf8.Valid(payload) || !validJSONSurrogates(payload) {
		return nil, fmt.Errorf("invalid UTF-8 JSON input")
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	value, err := decodeJSONValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing JSON data")
	}
	obj, ok := value.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("JSON input must be an object")
	}
	return obj, nil
}

func decodeJSONValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, fmt.Errorf("JSON nesting exceeds limit")
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delimiter {
	case '{':
		obj := make(map[string]interface{})
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, fmt.Errorf("invalid JSON object key")
			}
			if _, exists := obj[name]; exists {
				return nil, fmt.Errorf("duplicate JSON object key")
			}
			v, err := decodeJSONValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			obj[name] = v
		}
		if _, err := d.Token(); err != nil {
			return nil, err
		}
		return obj, nil
	case '[':
		list := make([]interface{}, 0)
		for d.More() {
			v, err := decodeJSONValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		if _, err := d.Token(); err != nil {
			return nil, err
		}
		return list, nil
	default:
		return nil, fmt.Errorf("invalid JSON delimiter")
	}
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
	if len(data) > 0 && (data[0] == '-' || data[0] >= '0' && data[0] <= '9') {
		return decimalIDKey(string(data))
	}
	return string(data)
}

// Canonicalize only numeric IDs (never tool arguments) without rounding or
// expanding powers of ten. Bound conversion of pathological exponent strings.
func decimalIDKey(raw string) string {
	coefficient, exp := raw, "0"
	if i := strings.IndexAny(raw, "eE"); i >= 0 {
		coefficient, exp = raw[:i], raw[i+1:]
	}
	neg := strings.HasPrefix(coefficient, "-")
	coefficient = strings.TrimPrefix(coefficient, "-")
	integer, fraction, _ := strings.Cut(coefficient, ".")
	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return "0"
	}
	significant := strings.TrimRight(digits, "0")
	// A huge exponent is not expanded into an enormous integer. Matching the
	// exact spelling is conservative for out-of-range protocol IDs.
	if len(exp) > 128 {
		return raw
	}
	exponent, ok := new(big.Int).SetString(exp, 10)
	if !ok {
		return raw
	}
	exponent.Add(exponent, big.NewInt(int64(len(digits)-len(significant)-len(fraction))))
	if neg {
		significant = "-" + significant
	}
	if exponent.Sign() == 0 {
		return significant
	}
	return significant + "e" + exponent.String()
}

// The standard decoder replaces unpaired escaped surrogates. Reject them
// before classification so the original forwarded bytes retain exact meaning.
func validJSONSurrogates(payload []byte) bool {
	for i := 0; i < len(payload); i++ {
		if payload[i] != 92 {
			continue
		}
		i++
		if i >= len(payload) || payload[i] != 'u' {
			continue
		}
		n, ok := jsonHexUnit(payload, i+1)
		if !ok {
			return false
		}
		i += 4
		switch {
		case n >= 0xd800 && n <= 0xdbff:
			if i+6 >= len(payload) || payload[i+1] != 92 || payload[i+2] != 'u' {
				return false
			}
			low, valid := jsonHexUnit(payload, i+3)
			if !valid || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		case n >= 0xdc00 && n <= 0xdfff:
			return false
		}
	}
	return true
}

func jsonHexUnit(payload []byte, start int) (uint64, bool) {
	if start+4 > len(payload) {
		return 0, false
	}
	n, err := strconv.ParseUint(string(payload[start:start+4]), 16, 16)
	return n, err == nil
}
