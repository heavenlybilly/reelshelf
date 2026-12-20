package downloads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

func encodeRPCRequest(mode protocolMode, method string, args Object, id uint64) ([]byte, error) {
	wireArgs := mapRPCArguments(mode, method, args)
	if mode == protocolJSONRPC {
		return json.Marshal(Object{
			"jsonrpc": "2.0",
			"method":  wireMethod(mode, method),
			"params":  wireArgs,
			"id":      id,
		})
	}
	return json.Marshal(Object{
		"method":    wireMethod(mode, method),
		"arguments": wireArgs,
	})
}

func wireMethod(mode protocolMode, method string) string {
	if mode == protocolJSONRPC {
		return strings.ReplaceAll(method, "-", "_")
	}
	return method
}

func mapRPCArguments(mode protocolMode, method string, args Object) Object {
	result := Object{}
	for key, value := range args {
		wireKey := key
		if mode == protocolLegacy {
			switch key {
			case "download_dir":
				wireKey = "download-dir"
			case "files_unwanted":
				wireKey = "files-unwanted"
			case "files_wanted":
				wireKey = "files-wanted"
			case "delete_local_data":
				wireKey = "delete-local-data"
			}
		}
		if key == "fields" && (method == "torrent-get" || method == "session-get") {
			result[wireKey] = mapRPCFields(mode, value)
			continue
		}
		result[wireKey] = value
	}
	return result
}

var legacyFieldNames = map[string]string{
	"activity_date":       "activityDate",
	"added_date":          "addedDate",
	"download_dir":        "downloadDir",
	"downloaded_ever":     "downloadedEver",
	"error_string":        "errorString",
	"eta":                 "eta",
	"file_stats":          "fileStats",
	"files":               "files",
	"hash_string":         "hashString",
	"is_stalled":          "isStalled",
	"labels":              "labels",
	"left_until_done":     "leftUntilDone",
	"name":                "name",
	"peers_connected":     "peersConnected",
	"peers_sending_to_us": "peersSendingToUs",
	"percent_done":        "percentDone",
	"queue_position":      "queuePosition",
	"rate_download":       "rateDownload",
	"rate_upload":         "rateUpload",
	"status":              "status",
	"total_size":          "totalSize",
	"tracker_stats":       "trackerStats",
	"upload_ratio":        "uploadRatio",
}

func mapRPCFields(mode protocolMode, value any) any {
	if mode != protocolLegacy {
		return value
	}
	rename := func(field string) string {
		if legacy, ok := legacyFieldNames[field]; ok {
			return legacy
		}
		return field
	}
	switch fields := value.(type) {
	case []string:
		result := make([]string, len(fields))
		for i, field := range fields {
			result[i] = rename(field)
		}
		return result
	case []any:
		result := make([]any, len(fields))
		for i, field := range fields {
			if text, ok := field.(string); ok {
				result[i] = rename(text)
			} else {
				result[i] = field
			}
		}
		return result
	default:
		return value
	}
}

func decodeRPCResponse(mode protocolMode, body []byte) (Object, error) {
	if mode == protocolJSONRPC {
		var payload struct {
			JSONRPC string          `json:"jsonrpc"`
			Result  json.RawMessage `json:"result"`
			Error   *struct {
				Code    int             `json:"code"`
				Message string          `json:"message"`
				Data    json.RawMessage `json:"data"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.JSONRPC != "2.0" {
			return nil, invalidTransmissionResponse()
		}
		if payload.Error != nil {
			return nil, invalidTransmissionResponse()
		}
		if len(payload.Result) == 0 || string(payload.Result) == "null" {
			return Object{}, nil
		}
		var arguments Object
		if err := json.Unmarshal(payload.Result, &arguments); err != nil || arguments == nil {
			return nil, invalidTransmissionResponse()
		}
		return arguments, nil
	}
	var payload struct {
		Arguments json.RawMessage `json:"arguments"`
		Result    string          `json:"result"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Result != "success" {
		return nil, invalidTransmissionResponse()
	}
	if len(payload.Arguments) == 0 || string(payload.Arguments) == "null" {
		return Object{}, nil
	}
	var arguments Object
	if err := json.Unmarshal(payload.Arguments, &arguments); err != nil || arguments == nil {
		return nil, invalidTransmissionResponse()
	}
	return arguments, nil
}

func invalidTransmissionResponse() error {
	return &Error{"TRANSMISSION_RESPONSE_INVALID", "Transmission вернул ошибку выполнения запроса.", 503}
}

func (c *Client) exchange(ctx context.Context, body []byte, session string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.options.BaseURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set("X-Transmission-Session-Id", session)
	}
	if c.options.Username != "" && c.options.Password != "" {
		req.SetBasicAuth(c.options.Username, c.options.Password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, unavailableTransmission()
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if readErr != nil {
		var transportErr net.Error
		if errors.As(readErr, &transportErr) || errors.Is(readErr, io.EOF) ||
			errors.Is(readErr, io.ErrUnexpectedEOF) || errors.Is(readErr, context.DeadlineExceeded) {
			return 0, nil, nil, unavailableTransmission()
		}
		return 0, nil, nil, invalidTransmissionResponse()
	}
	return resp.StatusCode, resp.Header, data, nil
}

func (c *Client) ensureProtocol(ctx context.Context) error {
	c.protocolMu.Lock()
	defer c.protocolMu.Unlock()
	if c.protocolReady {
		return nil
	}
	c.mu.Lock()
	session := c.sessionID
	c.mu.Unlock()
	body, err := encodeRPCRequest(protocolLegacy, "session-get", Object{}, 0)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, headers, response, err := c.exchange(ctx, body, session)
		if err != nil {
			return err
		}
		if token := headers.Get("X-Transmission-Session-Id"); status == http.StatusConflict && attempt == 0 && token != "" {
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			if version := strings.TrimSpace(headers.Get("X-Transmission-Rpc-Version")); version != "" {
				c.setProtocolLocked(protocolForVersion(version, 0), version, 0)
				return nil
			}
			continue
		}
		if status == http.StatusBadRequest || status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity {
			return c.probeModernLocked(ctx, session)
		}
		if status < 200 || status >= 300 {
			switch status {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return unavailableTransmission()
			}
			return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		if isJSONRPCResponse(response) {
			return c.probeModernLocked(ctx, session)
		}
		result, err := decodeRPCResponse(protocolLegacy, response)
		if err != nil {
			return err
		}
		version := text(result, "rpc-version-semver", "rpc_version_semver")
		number := int(count(result, "rpc-version", "rpc_version"))
		c.setProtocolLocked(protocolForVersion(version, number), version, number)
		return nil
	}
	return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
}

func (c *Client) probeModernLocked(ctx context.Context, session string) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	body, err := encodeRPCRequest(protocolJSONRPC, "session-get", Object{}, id)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, headers, response, err := c.exchange(ctx, body, session)
		if err != nil {
			return err
		}
		if token := headers.Get("X-Transmission-Session-Id"); status == http.StatusConflict && attempt == 0 && token != "" {
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			continue
		}
		if status < 200 || status >= 300 {
			switch status {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return unavailableTransmission()
			}
			return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		result, err := decodeRPCResponse(protocolJSONRPC, response)
		if err != nil {
			return err
		}
		version := text(result, "rpc_version_semver", "rpc-version-semver")
		number := int(count(result, "rpc_version", "rpc-version"))
		c.setProtocolLocked(protocolJSONRPC, version, number)
		return nil
	}
	return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
}

func isJSONRPCResponse(body []byte) bool {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(body, &value); err != nil {
		return false
	}
	raw, ok := value["jsonrpc"]
	return ok && strings.TrimSpace(string(raw)) == `"2.0"`
}

func protocolForVersion(semver string, number int) protocolMode {
	if semver != "" {
		major := semver
		if dot := strings.IndexByte(major, '.'); dot >= 0 {
			major = major[:dot]
		}
		if parsed, err := strconv.Atoi(major); err == nil {
			// Transmission 4.1.0-beta.2 reports RPC number 18 but
			// still uses the legacy 5.4.0 protocol.
			if parsed >= 6 {
				return protocolJSONRPC
			}
			return protocolLegacy
		}
	}
	if number >= 18 {
		return protocolJSONRPC
	}
	return protocolLegacy
}

func (c *Client) setProtocolLocked(mode protocolMode, version string, number int) {
	c.protocol = mode
	c.protocolReady = true
	if version != "" {
		c.rpcVersion = version
	}
	if number > 0 {
		c.rpcVersionNumber = number
	}
}

func unavailableTransmission() error {
	return &Error{"TRANSMISSION_UNAVAILABLE", "Не удалось подключиться к Transmission.", 503}
}

func transmissionUnavailable(err error) bool {
	var public *Error
	return errors.As(err, &public) && public.Code == "TRANSMISSION_UNAVAILABLE"
}
