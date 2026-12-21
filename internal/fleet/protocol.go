package fleet

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type RequestID string
type MessageKind string

const (
	MessageEnroll   MessageKind = "enroll"
	MessageEnrolled MessageKind = "enrolled"
	MessageHello    MessageKind = "hello"
	MessageHelloAck MessageKind = "hello_ack"
	MessageRequest  MessageKind = "request"
	MessageResponse MessageKind = "response"
	MessageChunk    MessageKind = "chunk"
	MessageEnd      MessageKind = "end"
	MessageCancel   MessageKind = "cancel"
	MessagePing     MessageKind = "ping"
	MessagePong     MessageKind = "pong"
)

const maxWireMessageBytes = 2 * 1024 * 1024

const (
	MethodReconcile     = "reconcile"
	MethodScale         = "scale"
	MethodLogs          = "logs"
	MethodMetrics       = "metrics"
	MethodDestroy       = "destroy"
	MethodRemoveNetwork = "remove_network"
	MethodArchiveVolume = "archive_volume"
	MethodRestoreVolume = "restore_volume"
	MethodDeleteVolume  = "delete_volume"
)

type WireMessage struct {
	Kind         MessageKind     `json:"kind"`
	RequestID    RequestID       `json:"request_id,omitempty"`
	Method       string          `json:"method,omitempty"`
	Params       json.RawMessage `json:"params,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	Data         string          `json:"data,omitempty"`
	Error        string          `json:"error,omitempty"`
	OK           bool            `json:"ok,omitempty"`
	NodeID       store.NodeID    `json:"node_id,omitempty"`
	Token        string          `json:"token,omitempty"`
	Name         string          `json:"name,omitempty"`
	Hostname     string          `json:"hostname,omitempty"`
	Address      string          `json:"address,omitempty"`
	ProxyPort    int             `json:"proxy_port,omitempty"`
	AgentVersion string          `json:"agent_version,omitempty"`
	OS           string          `json:"os,omitempty"`
	Arch         string          `json:"arch,omitempty"`
	ClientCert   string          `json:"client_cert,omitempty"`
	ClientKey    string          `json:"client_key,omitempty"`
}

type LogRequest struct {
	ServiceID store.ServiceID `json:"service_id"`
	Follow    bool            `json:"follow"`
	Tail      int             `json:"tail"`
	Since     time.Time       `json:"since"`
}

type ServiceRequest struct {
	ServiceID store.ServiceID `json:"service_id"`
}

type ServiceReleaseRequest struct {
	ServiceID store.ServiceID `json:"service_id"`
	ReleaseID store.ReleaseID `json:"release_id"`
}

type NetworkRequest struct {
	Name string `json:"name"`
}

func readWire(reader *bufio.Reader) (WireMessage, error) {
	var raw []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(raw)+len(part) > maxWireMessageBytes {
			return WireMessage{}, errors.New("message too large")
		}
		raw = append(raw, part...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return WireMessage{}, err
	}
	var msg WireMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return WireMessage{}, err
	}
	return msg, nil
}

func newRequestID() RequestID {
	b := make([]byte, 12)
	ignoreRead(rand.Read(b))
	return RequestID("rpc_" + hex.EncodeToString(b))
}
