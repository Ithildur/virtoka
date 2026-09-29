package httpboundary

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
)

const (
	maximumJSONDepth      = 32
	maximumJSONCollection = 1024
	maximumJSONString     = 16 * 1024
	maximumJSONKey        = 256
)

// decodeStrictJSON decodes one JSON value, rejecting duplicate and unknown fields.
func decodeStrictJSON(raw []byte, dst any, stringLimit int) error {
	if err := validateJSON(raw, stringLimit); err != nil {
		return err
	}
	return json.Unmarshal(raw, dst, json.RejectUnknownMembers(true))
}

func validateJSON(raw []byte, stringLimit int) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if err := validateJSONValue(decoder, 0, stringLimit); err != nil {
		return err
	}
	if _, err := decoder.ReadToken(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("json must contain a single value")
		}
		return err
	}
	return nil
}

func validateJSONValue(decoder *jsontext.Decoder, depth, stringLimit int) error {
	if depth > maximumJSONDepth {
		return fmt.Errorf("json nesting exceeds %d levels", maximumJSONDepth)
	}
	token, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() == 'n' {
		return fmt.Errorf("json null is not allowed; omit the field instead")
	}
	if token.Kind() == '"' && len(token.String()) > stringLimit {
		return fmt.Errorf("json string exceeds %d bytes", stringLimit)
	}
	switch token.Kind() {
	case '{':
		count := 0
		for decoder.PeekKind() != '}' {
			count++
			if count > maximumJSONCollection {
				return fmt.Errorf("json object exceeds %d fields", maximumJSONCollection)
			}
			token, err := decoder.ReadToken()
			if err != nil {
				return err
			}
			if len(token.String()) > maximumJSONKey {
				return fmt.Errorf("json object key exceeds %d bytes", maximumJSONKey)
			}
			if err := validateJSONValue(decoder, depth+1, stringLimit); err != nil {
				return err
			}
		}
	case '[':
		count := 0
		for decoder.PeekKind() != ']' {
			count++
			if count > maximumJSONCollection {
				return fmt.Errorf("json array exceeds %d items", maximumJSONCollection)
			}
			if err := validateJSONValue(decoder, depth+1, stringLimit); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = decoder.ReadToken()
	return err
}
