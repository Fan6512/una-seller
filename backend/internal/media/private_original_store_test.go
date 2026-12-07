package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"testing"
)

type testPrivateObjects struct {
	data              map[string][]byte
	creates, reads    int
	createErr, getErr error
	lastBody          *testReadBody
	readOverride      []byte
}

type testReadBody struct {
	*bytes.Reader
	closed bool
}

func (b *testReadBody) Close() error { b.closed = true; return nil }
func (s *testPrivateObjects) Create(_ context.Context, key, _ string, data []byte) error {
	s.creates++
	if s.createErr != nil {
		return s.createErr
	}
	if _, ok := s.data[key]; ok {
		return ErrOriginalAlreadyExists
	}
	s.data[key] = bytes.Clone(data)
	return nil
}
func (s *testPrivateObjects) Get(_ context.Context, key string) (io.ReadCloser, error) {
	s.reads++
	if s.getErr != nil {
		return nil, s.getErr
	}
	data := s.data[key]
	if s.readOverride != nil {
		data = s.readOverride
	}
	s.lastBody = &testReadBody{Reader: bytes.NewReader(data)}
	return s.lastBody, nil
}
func testStorePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestStoreVerifiedOriginalPrivateDedup(t *testing.T) {
	const owner1 = "11111111-1111-1111-1111-111111111111"
	const owner2 = "22222222-2222-2222-2222-222222222222"
	data := testStorePNG(t)
	s := &testPrivateObjects{data: map[string][]byte{}}
	first, err := StoreVerifiedOriginal(context.Background(), s, owner1, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	second, err := StoreVerifiedOriginal(context.Background(), s, owner1, bytes.NewReader(data))
	if err != nil || first != second || s.reads != 2 || len(s.data) != 1 || !s.lastBody.closed {
		t.Fatalf("dedup not independently verified: %v", err)
	}
	third, err := StoreVerifiedOriginal(context.Background(), s, owner2, bytes.NewReader(data))
	if err != nil || third.ObjectKey == first.ObjectKey || len(s.data) != 2 || third.SHA256 != first.SHA256 {
		t.Fatalf("owner isolation failed: %v", err)
	}
}
func TestStoreVerifiedOriginalRejectsUnverified(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	data := testStorePNG(t)
	changed := bytes.Clone(data)
	changed[len(changed)-1] ^= 1
	for _, tc := range []struct {
		name              string
		createErr, getErr error
		override          []byte
		want              error
		reads             int
	}{
		{"conditional conflict", ErrOriginalConflict, nil, nil, ErrOriginalConflict, 0},
		{"failed write", errors.New("sensitive provider error"), nil, nil, ErrOriginalStorage, 0},
		{"failed read", nil, errors.New("sensitive provider error"), nil, ErrOriginalStorage, 1},
		{"wrong existing bytes", ErrOriginalAlreadyExists, nil, changed, ErrOriginalMismatch, 1},
		{"truncated", nil, nil, data[:len(data)-1], ErrOriginalMismatch, 1},
		{"oversized", nil, nil, append(bytes.Clone(data), 0), ErrOriginalMismatch, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &testPrivateObjects{data: map[string][]byte{}, createErr: tc.createErr, getErr: tc.getErr, readOverride: tc.override}
			got, err := StoreVerifiedOriginal(context.Background(), s, owner, bytes.NewReader(data))
			if !errors.Is(err, tc.want) || got != (VerifiedOriginal{}) || s.reads != tc.reads || s.creates != 1 {
				t.Fatalf("got %v, %v; reads=%d writes=%d", got, err, s.reads, s.creates)
			}
			if s.lastBody != nil && !s.lastBody.closed {
				t.Fatal("leaked read body")
			}
		})
	}
}
func TestStoreVerifiedOriginalInvalidOrCanceled(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	s := &testPrivateObjects{data: map[string][]byte{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := StoreVerifiedOriginal(ctx, s, owner, bytes.NewReader(testStorePNG(t))); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := StoreVerifiedOriginal(context.Background(), s, "../invalid", bytes.NewReader(testStorePNG(t))); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal(err)
	}
	if _, err := StoreVerifiedOriginal(context.Background(), s, owner, bytes.NewReader([]byte("invalid"))); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal(err)
	}
	if s.creates != 0 || s.reads != 0 {
		t.Fatal("invalid input caused storage IO")
	}
}
