package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"
)

// 测试用最便宜的 argon2id 参数：格式与默认参数无关，参数随文件存储。
var testKDF = kdfParams{time: 1, memory: 8, threads: 1}

func sealed(t *testing.T, plain []byte, passphrase string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := newEncrypter(&buf, passphrase, testKDF)
	if err != nil {
		t.Fatal(err)
	}
	// 用不整齐的小块写入，覆盖缓冲区跨块的情形。
	for p := plain; len(p) > 0; {
		n := min(len(p), 1000)
		if _, err := w.Write(p[:n]); err != nil {
			t.Fatal(err)
		}
		p = p[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func opened(data []byte, passphrase string) ([]byte, error) {
	r, err := newDecrypter(bytes.NewReader(data), passphrase)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCryptRoundTrip(t *testing.T) {
	const tag = 16
	for _, size := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3 * chunkSize, 3*chunkSize + 17} {
		plain := randomBytes(t, size)
		data := sealed(t, plain, "correct horse")
		// 明文恰好是整块时末块是满的一块，不会多出一个空块；空明文也有一个（空的）末块。
		chunks := max(1, (size+chunkSize-1)/chunkSize)
		if want := headerLen + size + chunks*tag; len(data) != want {
			t.Errorf("size %d: ciphertext is %d bytes, want %d", size, len(data), want)
		}
		got, err := opened(data, "correct horse")
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("size %d: round trip = %d bytes, %v", size, len(got), err)
		}
	}
}

func TestCryptRejects(t *testing.T) {
	plain := randomBytes(t, 3*chunkSize+17)
	good := sealed(t, plain, "correct horse")
	chunk := chunkSize + 16
	body := func(i int) []byte { return good[headerLen+i*chunk : min(len(good), headerLen+(i+1)*chunk)] }
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	flip := func(i int) []byte {
		b := bytes.Clone(good)
		b[i] ^= 1
		return b
	}
	isInvalid := func(err error) bool {
		var ie *InvalidError
		return errors.As(err, &ie)
	}
	isBadPass := func(err error) bool { return errors.Is(err, ErrBadPassphrase) }
	isTooNew := func(err error) bool { return errors.Is(err, ErrTooNew) }

	tests := []struct {
		name       string
		data       []byte
		passphrase string
		want       func(error) bool
	}{
		{"wrong passphrase", good, "wrong horse", isBadPass},
		{"salt changed", flip(headerLen - 1), "correct horse", isBadPass},
		{"kdf time changed", func() []byte { b := bytes.Clone(good); b[len(magic)+4] = 2; return b }(), "correct horse", isBadPass},
		{"newer format", func() []byte { b := bytes.Clone(good); b[len(magic)] = 2; return b }(), "correct horse", isTooNew},
		{"format 0", func() []byte { b := bytes.Clone(good); b[len(magic)] = 0; return b }(), "correct horse", isInvalid},
		{"absurd kdf memory", func() []byte { b := bytes.Clone(good); b[len(magic)+5] = 0xff; return b }(), "correct horse", isInvalid},
		{"not encrypted", []byte("plain text, not a backup at all......"), "correct horse", isInvalid},
		{"empty", nil, "correct horse", isInvalid},
		{"truncated header", good[:headerLen-3], "correct horse", isInvalid},
		{"byte flipped in a later chunk", flip(headerLen + chunk + 5), "correct horse", isInvalid},
		{"byte flipped in the last chunk", flip(len(good) - 1), "correct horse", isInvalid},
		{"truncated at a chunk boundary", good[:headerLen+3*chunk], "correct horse", isInvalid},
		{"truncated inside the last chunk", good[:len(good)-5], "correct horse", isInvalid},
		{"truncated inside a middle chunk", good[:headerLen+chunk+100], "correct horse", isInvalid},
		{"chunk dropped", join(good[:headerLen], body(0), body(2), body(3)), "correct horse", isInvalid},
		{"chunks swapped", join(good[:headerLen], body(0), body(2), body(1), body(3)), "correct horse", isInvalid},
		{"chunk repeated", join(good[:headerLen], body(0), body(1), body(1), body(2), body(3)), "correct horse", isInvalid},
		{"garbage appended", join(good, []byte("x")), "correct horse", isInvalid},
		{"last chunk repeated", join(good, body(3)), "correct horse", isInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := opened(tt.data, tt.passphrase)
			if !tt.want(err) {
				t.Fatalf("err = %v (read %d bytes), want a different kind of error", err, len(got))
			}
		})
	}
}

// 加密流的解密不会交出未经认证的明文：被篡改的块之前的块可以读到，篡改的那一块一个字节都读不到。
func TestCryptReleasesOnlyAuthenticatedChunks(t *testing.T) {
	plain := randomBytes(t, 2*chunkSize+1)
	data := sealed(t, plain, "correct horse")
	data[headerLen+chunkSize+16+10] ^= 1 // 第二块
	r, err := newDecrypter(bytes.NewReader(data), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err == nil || len(got) != chunkSize || !bytes.Equal(got, plain[:chunkSize]) {
		t.Errorf("read %d bytes, err %v; want exactly the first chunk and an error", len(got), err)
	}
}
