package backup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
)

// 加密格式（版本 1）：整个 tar.gz 用口令加密。口令经 argon2id 派生 AES-256 密钥，明文按 64 KiB 分块，
// 每块单独用 AES-256-GCM 封装（与 age 的 STREAM 同一思路），所以解密可以流式进行，每块在交出之前都已通过认证。
//
//	头部（34 字节）：魔数 "CANTABOX"(8) | 格式版本 1(1) | argon2id 的 time(4) | memory KiB(4) | threads(1) | 盐(16)，整数大端
//	之后是若干块：每块是一段 GCM 密文（明文至多 64 KiB，另加 16 字节标签）；只有最后一块可以短于 64 KiB+16。
//	nonce（12 字节）= 块序号（8 字节大端）| 0 0 0 | 末块标记（最后一块为 1，其余为 0）；每块的附加数据都是整个头部。
//
// 抗篡改与截断：头部任何一个字节变了，要么派生出的密钥不同、要么附加数据不符，第一块就打不开；块序号进了 nonce，
// 调换、删除、重复块都打不开；末块标记让截断可以检出：恰好在块边界处截断时，读到的最后一块是按"非末块"封装的。
// 盐每个文件随机生成，所以每个文件的密钥都不同，nonce 用计数器即可。
const (
	cryptVersion = 1
	chunkSize    = 64 << 10
	saltLen      = 16
	magic        = "CANTABOX"
	headerLen    = len(magic) + 1 + 4 + 4 + 1 + saltLen
)

var cryptMagic = []byte(magic)

// kdfParams 是 argon2id 的参数，随文件存储：将来调高默认值，旧备份照样能解开。
type kdfParams struct {
	time    uint32
	memory  uint32 // KiB
	threads uint8
}

// defaultKDF 取 RFC 9106 的第二推荐配置（64 MiB、3 次、4 线程）。导出与导入都很少发生，比登录的哈希（auth.defaultParams）贵得多也无妨。
var defaultKDF = kdfParams{time: 3, memory: 64 << 10, threads: 4}

// 读取时的上限：防止一个被改过头部的文件让导入申请 GB 级内存或算上几分钟。
const (
	maxKDFTime    = 16
	maxKDFMemory  = 256 << 10
	maxKDFThreads = 16
)

// encrypted 报告 head（文件的开头几个字节）是不是加密备份的魔数。
func encrypted(head []byte) bool { return bytes.HasPrefix(head, cryptMagic) }

func newAEAD(passphrase string, p kdfParams, salt []byte) (cipher.AEAD, error) {
	key := argon2.IDKey([]byte(passphrase), salt, p.time, p.memory, p.threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func chunkNonce(seq uint64, last bool) []byte {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce, seq)
	if last {
		nonce[11] = 1
	}
	return nonce
}

// encrypter 把写入的明文分块加密后写给 w。必须 Close，最后一块（带末块标记）在 Close 时才写出。
type encrypter struct {
	w    io.Writer
	aead cipher.AEAD
	aad  []byte
	buf  []byte // 还没封装的明文，容量 chunkSize
	out  []byte
	seq  uint64
	err  error
}

// newEncrypter 写出头部并返回加密的 Writer。
func newEncrypter(w io.Writer, passphrase string, p kdfParams) (io.WriteCloser, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	hdr := make([]byte, 0, headerLen)
	hdr = append(hdr, cryptMagic...)
	hdr = append(hdr, cryptVersion)
	hdr = binary.BigEndian.AppendUint32(hdr, p.time)
	hdr = binary.BigEndian.AppendUint32(hdr, p.memory)
	hdr = append(hdr, p.threads)
	hdr = append(hdr, salt...)
	aead, err := newAEAD(passphrase, p, salt)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(hdr); err != nil {
		return nil, err
	}
	return &encrypter{w: w, aead: aead, aad: hdr, buf: make([]byte, 0, chunkSize)}, nil
}

func (e *encrypter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n := 0
	for len(p) > 0 {
		// 缓冲区满了、后面还有数据，它才确定不是最后一块：末块总在 Close 时写，哪怕恰好是满的一块。
		if len(e.buf) == chunkSize {
			if e.err = e.seal(false); e.err != nil {
				return n, e.err
			}
		}
		k := copy(e.buf[len(e.buf):chunkSize], p)
		e.buf = e.buf[:len(e.buf)+k]
		p = p[k:]
		n += k
	}
	return n, nil
}

func (e *encrypter) seal(last bool) error {
	e.out = e.aead.Seal(e.out[:0], chunkNonce(e.seq, last), e.buf, e.aad)
	e.seq++
	e.buf = e.buf[:0]
	_, err := e.w.Write(e.out)
	return err
}

func (e *encrypter) Close() error {
	if e.err != nil {
		return e.err
	}
	e.err = errors.New("backup: write to a closed encrypter")
	return e.seal(true)
}

// decrypter 逐块解密并认证。错误：第一块打不开是 ErrBadPassphrase（口令不对，或头部、第一块坏了，无从区分）；
// 之后的块打不开、截断、末块之后还有数据都是 *InvalidError；底层读取的错误原样返回。
type decrypter struct {
	r     *bufio.Reader
	aead  cipher.AEAD
	aad   []byte
	in    []byte
	plain []byte // 已解密、还没被读走的明文
	seq   uint64
	done  bool // 已经读到末块
	err   error
}

// newDecrypter 读头部、派生密钥。r 必须从文件开头读起。
func newDecrypter(r io.Reader, passphrase string) (io.Reader, error) {
	hdr := make([]byte, headerLen)
	if _, err := io.ReadFull(r, hdr); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, invalid("the encrypted backup is truncated")
		}
		return nil, err
	}
	if !encrypted(hdr) {
		return nil, invalid("not an encrypted cantabox backup")
	}
	rest := hdr[len(cryptMagic):]
	switch v := rest[0]; {
	case v > cryptVersion:
		return nil, fmt.Errorf("%w (encryption format %d)", ErrTooNew, v)
	case v < cryptVersion:
		return nil, invalid("unknown encryption format %d", v)
	}
	p := kdfParams{time: binary.BigEndian.Uint32(rest[1:5]), memory: binary.BigEndian.Uint32(rest[5:9]), threads: rest[9]}
	if p.time < 1 || p.time > maxKDFTime || p.memory < 1 || p.memory > maxKDFMemory || p.threads < 1 || p.threads > maxKDFThreads {
		return nil, invalid("the encrypted backup has unsupported key derivation parameters")
	}
	aead, err := newAEAD(passphrase, p, rest[10:])
	if err != nil {
		return nil, err
	}
	return &decrypter{r: bufio.NewReaderSize(r, chunkSize+aead.Overhead()+1), aead: aead, aad: hdr, in: make([]byte, chunkSize+aead.Overhead())}, nil
}

func (d *decrypter) Read(p []byte) (int, error) {
	for len(d.plain) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		d.err = d.next()
	}
	n := copy(p, d.plain)
	d.plain = d.plain[n:]
	return n, nil
}

func (d *decrypter) next() error {
	if d.done {
		if _, err := d.r.ReadByte(); err != io.EOF {
			if err != nil {
				return err
			}
			return invalid("unexpected data after the end of the encrypted backup")
		}
		return io.EOF
	}
	n, err := io.ReadFull(d.r, d.in)
	last := false
	switch {
	case err == io.EOF: // 该有一块的地方什么都没有：在块边界处被截断，末块丢了
		return invalid("the encrypted backup is truncated")
	case err == io.ErrUnexpectedEOF:
		last = true // 短块只能是末块
	case err != nil:
		return err
	default:
		// 满的一块后面没有数据了，它就是末块（明文恰好是 64 KiB 的整数倍）。
		if _, err := d.r.Peek(1); err == io.EOF {
			last = true
		} else if err != nil {
			return err
		}
	}
	plain, err := d.aead.Open(d.in[:0], chunkNonce(d.seq, last), d.in[:n], d.aad)
	if err != nil {
		if d.seq == 0 {
			return ErrBadPassphrase
		}
		return invalid("the encrypted backup is damaged or has been tampered with")
	}
	d.seq++
	d.done = last
	d.plain = plain
	return nil
}
