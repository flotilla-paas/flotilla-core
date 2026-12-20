package fleet

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const enrollmentKeyPrefix = "fne_"

type enrollmentPayload struct {
	Version  int    `json:"v"`
	Endpoint string `json:"u"`
	CACert   string `json:"c"`
	Token    string `json:"t"`
}

func encodeEnrollmentKey(endpoint string, caPEM []byte, token string) (string, error) {
	payload := enrollmentPayload{
		Version:  1,
		Endpoint: endpoint,
		CACert:   base64.RawStdEncoding.EncodeToString(caPEM),
		Token:    token,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return enrollmentKeyPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeEnrollmentKey(key string) (endpoint string, caPEM []byte, token string, err error) {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, enrollmentKeyPrefix) {
		return "", nil, "", fmt.Errorf("enrollment key must start with %s", enrollmentKeyPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(key, enrollmentKeyPrefix))
	if err != nil {
		return "", nil, "", fmt.Errorf("decode enrollment key: %w", err)
	}
	var payload enrollmentPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", nil, "", fmt.Errorf("parse enrollment key: %w", err)
	}
	if payload.Version != 1 || payload.Endpoint == "" || payload.CACert == "" || payload.Token == "" {
		return "", nil, "", fmt.Errorf("invalid enrollment key")
	}
	caPEM, err = base64.RawStdEncoding.DecodeString(payload.CACert)
	if err != nil {
		return "", nil, "", fmt.Errorf("decode enrollment CA: %w", err)
	}
	return payload.Endpoint, caPEM, payload.Token, nil
}
