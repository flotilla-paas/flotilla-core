package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestNodeEnrollmentKeySingleUseAndExpiry(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { ignoreErr(st.Close()) }()
	ctx := context.Background()
	now := time.Now().UTC()
	key := &NodeEnrollmentKey{
		ID:        "nek_1",
		TokenHash: "hash1",
		Prefix:    "enr_abc",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	if err := st.CreateNodeEnrollmentKey(ctx, key); err != nil {
		t.Fatalf("create key: %v", err)
	}
	got, err := st.ConsumeNodeEnrollmentKey(ctx, "hash1", now)
	if err != nil {
		t.Fatalf("consume key: %v", err)
	}
	if got.ID != key.ID || got.UsedAt == nil {
		t.Fatalf("consumed key = %+v", got)
	}
	if _, err := st.ConsumeNodeEnrollmentKey(ctx, "hash1", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("reuse err = %v", err)
	}
	expired := &NodeEnrollmentKey{
		ID:        "nek_2",
		TokenHash: "hash2",
		Prefix:    "enr_def",
		CreatedAt: now,
		ExpiresAt: now.Add(-time.Minute),
	}
	if err := st.CreateNodeEnrollmentKey(ctx, expired); err != nil {
		t.Fatalf("create expired key: %v", err)
	}
	if _, err := st.ConsumeNodeEnrollmentKey(ctx, "hash2", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired key err = %v", err)
	}
}

func TestNodesCRUDAndLocalNodeMigration(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { ignoreErr(st.Close()) }()
	ctx := context.Background()
	local, err := st.GetNode(ctx, LocalNodeID)
	if err != nil {
		t.Fatalf("local node: %v", err)
	}
	if !local.IsLocal || local.Status != NodeStatusOnline {
		t.Fatalf("local node = %+v", local)
	}
	now := time.Now().UTC()
	node := &Node{ID: "nod_1", Name: "worker", Status: NodeStatusOnline, Address: "10.0.0.5", ProxyPort: 18080, AgentVersion: "v1", OS: "linux", Arch: "amd64", CreatedAt: now, UpdatedAt: now}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatalf("create node: %v", err)
	}
	nodes, err := st.ListNodes(ctx)
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes = %d", len(nodes))
	}
	node.Draining = true
	node.ConnectionHint = "root@10.0.0.5"
	if err := st.UpdateNode(ctx, node); err != nil {
		t.Fatalf("update node: %v", err)
	}
	got, err := st.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if !got.Draining || got.ConnectionHint != "root@10.0.0.5" {
		t.Fatalf("node = %+v", got)
	}
	if err := st.DeleteNode(ctx, node.ID); err != nil {
		t.Fatalf("delete node: %v", err)
	}
	if _, err := st.GetNode(ctx, node.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted node err = %v", err)
	}
}
