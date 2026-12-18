package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 2
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

var ErrInvalidHash = errors.New("invalid password hash")

var argonSlots = make(chan struct{}, 2)
var argonAdmission = make(chan struct{}, 8)

var ErrPasswordBusy = errors.New("password hashing busy")

func deriveKey(ctx context.Context, password string, salt []byte, time, memory uint32, threads uint8, keyLen uint32) ([]byte, error) {
	select {
	case argonAdmission <- struct{}{}:
		defer func() { <-argonAdmission }()
	default:
		return nil, ErrPasswordBusy
	}
	select {
	case argonSlots <- struct{}{}:
		defer func() { <-argonSlots }()
		return argon2.IDKey([]byte(password), salt, time, memory, threads, keyLen), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func HashPassword(password string) (string, error) {
	return HashPasswordContext(context.Background(), password)
}

func HashPasswordContext(ctx context.Context, password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := deriveKey(ctx, password, salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

func VerifyPassword(encoded, password string) (bool, error) {
	return VerifyPasswordContext(context.Background(), encoded, password)
}

func VerifyPasswordContext(ctx context.Context, encoded, password string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, ErrInvalidHash
	}
	version, err := strconv.Atoi(strings.TrimPrefix(parts[2], "v="))
	if err != nil || version != argon2.Version {
		return false, ErrInvalidHash
	}
	params := strings.Split(parts[3], ",")
	if len(params) != 3 {
		return false, ErrInvalidHash
	}
	memory, err := parseParam(params[0], "m=")
	if err != nil {
		return false, ErrInvalidHash
	}
	iterations, err := parseParam(params[1], "t=")
	if err != nil {
		return false, ErrInvalidHash
	}
	threads, err := parseParam(params[2], "p=")
	if err != nil {
		return false, ErrInvalidHash
	}
	if memory == 0 || memory > 1<<20 || iterations == 0 || iterations > 20 || threads == 0 || threads > 255 {
		return false, ErrInvalidHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, ErrInvalidHash
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, ErrInvalidHash
	}
	got, err := deriveKey(ctx, password, salt, uint32(iterations), uint32(memory), uint8(threads), uint32(len(want)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

func parseParam(raw, prefix string) (int, error) {
	return strconv.Atoi(strings.TrimPrefix(raw, prefix))
}
