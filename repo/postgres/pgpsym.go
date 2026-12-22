package postgres

// Minimal OpenPGP symmetric encryption, wire-compatible with PostgreSQL
// pgcrypto's pgp_sym_encrypt()/pgp_sym_decrypt() (RFC 4880), implemented with
// the standard library only, so account numbers can be encrypted and decrypted
// in Go on databases where the pgcrypto extension is not installed.
//
// Encrypt produces exactly what pgp_sym_encrypt produces with its defaults:
// a symmetric-key session packet (AES-128, iterated+salted SHA-1 S2K) followed
// by an integrity-protected data packet (MDC) wrapping a text literal packet.
// Decrypt accepts pgcrypto's output with its supported options: AES-128/192/256
// or 3DES, MD5/SHA-1/SHA-2 S2K, simple/salted/iterated S2K, an optional
// separate session key, ZIP/ZLIB compression, and partial body lengths.

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
)

const (
	pgpTagSKESK      = 3
	pgpTagCompressed = 8
	pgpTagLiteral    = 11
	pgpTagSEIPD      = 18
	pgpTagMDC        = 19

	pgpCipher3DES   = 2
	pgpCipherAES128 = 7
	pgpCipherAES192 = 8
	pgpCipherAES256 = 9

	pgpHashMD5    = 1
	pgpHashSHA1   = 2
	pgpHashSHA256 = 8
	pgpHashSHA384 = 9
	pgpHashSHA512 = 10
	pgpHashSHA224 = 11

	// 0x60 = 65536 bytes hashed, inside pgcrypto's default s2k-count range.
	pgpS2KCountByte = 0x60
)

var errPGPFormat = errors.New("pgp: malformed or unsupported message")

// pgpSymEncrypt encrypts plaintext with passphrase the way pgp_sym_encrypt does.
func pgpSymEncrypt(plaintext, passphrase []byte) ([]byte, error) {
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := pgpS2K(pgpHashSHA1, 3, salt, pgpS2KCountByte, passphrase, 16)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	skesk := append([]byte{4, pgpCipherAES128, 3, pgpHashSHA1}, salt...)
	skesk = append(skesk, pgpS2KCountByte)
	pgpWritePacket(&out, pgpTagSKESK, skesk)

	// Literal packet: text mode, no file name, zero date.
	var lit bytes.Buffer
	lit.Write([]byte{'t', 0, 0, 0, 0, 0})
	lit.Write(plaintext)
	var inner bytes.Buffer
	pgpWritePacket(&inner, pgpTagLiteral, lit.Bytes())

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	bs := block.BlockSize()
	prefix := make([]byte, bs+2)
	if _, err := rand.Read(prefix[:bs]); err != nil {
		return nil, err
	}
	prefix[bs], prefix[bs+1] = prefix[bs-2], prefix[bs-1]

	plain := append(append([]byte{}, prefix...), inner.Bytes()...)
	plain = append(plain, 0xD3, 0x14) // MDC packet header, hashed too
	mdc := sha1.Sum(plain)
	plain = append(plain, mdc[:]...)

	enc := make([]byte, len(plain))
	cipher.NewCFBEncrypter(block, make([]byte, bs)).XORKeyStream(enc, plain)
	pgpWritePacket(&out, pgpTagSEIPD, append([]byte{1}, enc...))
	return out.Bytes(), nil
}

// pgpSymDecrypt decrypts a pgp_sym_encrypt message and returns the literal data.
func pgpSymDecrypt(msg, passphrase []byte) ([]byte, error) {
	pkts, err := pgpReadPackets(msg)
	if err != nil {
		return nil, err
	}
	var key []byte
	var algo byte
	for _, p := range pkts {
		switch p.tag {
		case pgpTagSKESK:
			if key, algo, err = pgpSessionKey(p.body, passphrase); err != nil {
				return nil, err
			}
		case pgpTagSEIPD:
			if key == nil {
				return nil, errPGPFormat
			}
			inner, err := pgpDecryptSEIPD(p.body, key, algo)
			if err != nil {
				return nil, err
			}
			return pgpLiteralData(inner, 0)
		}
	}
	return nil, errPGPFormat
}

type pgpPacket struct {
	tag  byte
	body []byte
}

func pgpWritePacket(w *bytes.Buffer, tag byte, body []byte) {
	w.WriteByte(0xC0 | tag) // new-format header
	n := len(body)
	switch {
	case n < 192:
		w.WriteByte(byte(n))
	case n < 8384:
		n -= 192
		w.WriteByte(byte(n>>8) + 192)
		w.WriteByte(byte(n))
	default:
		w.WriteByte(255)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		w.Write(b[:])
	}
	w.Write(body)
}

func pgpReadPackets(data []byte) ([]pgpPacket, error) {
	var pkts []pgpPacket
	r := bytes.NewReader(data)
	for r.Len() > 0 {
		h, _ := r.ReadByte()
		if h&0x80 == 0 {
			return nil, errPGPFormat
		}
		var tag byte
		var body []byte
		if h&0x40 != 0 { // new format, possibly partial body lengths
			tag = h & 0x3F
			for {
				n, partial, err := pgpNewLength(r)
				if err != nil {
					return nil, err
				}
				chunk := make([]byte, n)
				if _, err := io.ReadFull(r, chunk); err != nil {
					return nil, errPGPFormat
				}
				body = append(body, chunk...)
				if !partial {
					break
				}
			}
		} else { // old format
			tag = (h >> 2) & 0x0F
			var n int
			switch h & 3 {
			case 0:
				b, err := r.ReadByte()
				if err != nil {
					return nil, errPGPFormat
				}
				n = int(b)
			case 1:
				var b [2]byte
				if _, err := io.ReadFull(r, b[:]); err != nil {
					return nil, errPGPFormat
				}
				n = int(binary.BigEndian.Uint16(b[:]))
			case 2:
				var b [4]byte
				if _, err := io.ReadFull(r, b[:]); err != nil {
					return nil, errPGPFormat
				}
				n = int(binary.BigEndian.Uint32(b[:]))
			default:
				n = r.Len()
			}
			if n > r.Len() {
				return nil, errPGPFormat
			}
			body = make([]byte, n)
			io.ReadFull(r, body)
		}
		pkts = append(pkts, pgpPacket{tag: tag, body: body})
	}
	return pkts, nil
}

func pgpNewLength(r *bytes.Reader) (n int, partial bool, err error) {
	o, err := r.ReadByte()
	if err != nil {
		return 0, false, errPGPFormat
	}
	switch {
	case o < 192:
		return int(o), false, nil
	case o < 224:
		o2, err := r.ReadByte()
		if err != nil {
			return 0, false, errPGPFormat
		}
		return (int(o)-192)<<8 + int(o2) + 192, false, nil
	case o == 255:
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, false, errPGPFormat
		}
		return int(binary.BigEndian.Uint32(b[:])), false, nil
	default:
		return 1 << (o & 0x1F), true, nil
	}
}

// pgpSessionKey derives the session key from a symmetric-key session packet.
func pgpSessionKey(body, passphrase []byte) ([]byte, byte, error) {
	if len(body) < 4 || body[0] != 4 {
		return nil, 0, errPGPFormat
	}
	algo := body[1]
	keyLen, err := pgpKeyLen(algo)
	if err != nil {
		return nil, 0, err
	}
	mode, hashAlgo := body[2], body[3]
	rest := body[4:]
	var salt []byte
	var count byte
	switch mode {
	case 0:
	case 1:
		if len(rest) < 8 {
			return nil, 0, errPGPFormat
		}
		salt, rest = rest[:8], rest[8:]
	case 3:
		if len(rest) < 9 {
			return nil, 0, errPGPFormat
		}
		salt, count, rest = rest[:8], rest[8], rest[9:]
	default:
		return nil, 0, errPGPFormat
	}
	key, err := pgpS2K(hashAlgo, mode, salt, count, passphrase, keyLen)
	if err != nil {
		return nil, 0, err
	}
	if len(rest) == 0 {
		return key, algo, nil
	}
	// Separate session key (pgcrypto option sess-key=1), encrypted with the
	// S2K key in CFB mode with a zero IV: [cipher algo][session key].
	block, err := pgpNewBlock(algo, key)
	if err != nil {
		return nil, 0, err
	}
	dec := make([]byte, len(rest))
	cipher.NewCFBDecrypter(block, make([]byte, block.BlockSize())).XORKeyStream(dec, rest)
	sessAlgo := dec[0]
	sessLen, err := pgpKeyLen(sessAlgo)
	if err != nil || len(dec)-1 != sessLen {
		return nil, 0, errPGPFormat
	}
	return dec[1:], sessAlgo, nil
}

func pgpDecryptSEIPD(body, key []byte, algo byte) ([]byte, error) {
	if len(body) < 1 || body[0] != 1 {
		return nil, errPGPFormat
	}
	block, err := pgpNewBlock(algo, key)
	if err != nil {
		return nil, err
	}
	bs := block.BlockSize()
	enc := body[1:]
	if len(enc) < bs+2+22 {
		return nil, errPGPFormat
	}
	plain := make([]byte, len(enc))
	cipher.NewCFBDecrypter(block, make([]byte, bs)).XORKeyStream(plain, enc)
	if plain[bs] != plain[bs-2] || plain[bs+1] != plain[bs-1] {
		return nil, errors.New("pgp: wrong key or corrupt data")
	}
	mdcAt := len(plain) - 22
	if plain[mdcAt] != 0xD3 || plain[mdcAt+1] != 0x14 {
		return nil, errors.New("pgp: wrong key or corrupt data")
	}
	sum := sha1.Sum(plain[:mdcAt+2])
	if subtle.ConstantTimeCompare(sum[:], plain[mdcAt+2:]) != 1 {
		return nil, errors.New("pgp: integrity check failed")
	}
	return plain[bs+2 : mdcAt], nil
}

func pgpLiteralData(data []byte, depth int) ([]byte, error) {
	if depth > 2 {
		return nil, errPGPFormat
	}
	pkts, err := pgpReadPackets(data)
	if err != nil {
		return nil, err
	}
	for _, p := range pkts {
		switch p.tag {
		case pgpTagLiteral:
			b := p.body
			if len(b) < 2 {
				return nil, errPGPFormat
			}
			nameLen := int(b[1])
			if len(b) < 2+nameLen+4 {
				return nil, errPGPFormat
			}
			return b[2+nameLen+4:], nil
		case pgpTagCompressed:
			if len(p.body) < 1 {
				return nil, errPGPFormat
			}
			var rc io.ReadCloser
			switch p.body[0] {
			case 0:
				rc = io.NopCloser(bytes.NewReader(p.body[1:]))
			case 1:
				rc = flate.NewReader(bytes.NewReader(p.body[1:]))
			case 2:
				if rc, err = zlib.NewReader(bytes.NewReader(p.body[1:])); err != nil {
					return nil, errPGPFormat
				}
			default:
				return nil, errPGPFormat
			}
			raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			if err != nil {
				return nil, errPGPFormat
			}
			return pgpLiteralData(raw, depth+1)
		}
	}
	return nil, errPGPFormat
}

func pgpKeyLen(algo byte) (int, error) {
	switch algo {
	case pgpCipherAES128:
		return 16, nil
	case pgpCipherAES192:
		return 24, nil
	case pgpCipherAES256:
		return 32, nil
	case pgpCipher3DES:
		return 24, nil
	}
	return 0, fmt.Errorf("pgp: unsupported cipher algorithm %d", algo)
}

func pgpNewBlock(algo byte, key []byte) (cipher.Block, error) {
	switch algo {
	case pgpCipherAES128, pgpCipherAES192, pgpCipherAES256:
		return aes.NewCipher(key)
	case pgpCipher3DES:
		return des.NewTripleDESCipher(key)
	}
	return nil, fmt.Errorf("pgp: unsupported cipher algorithm %d", algo)
}

func pgpNewHash(algo byte) (func() hash.Hash, error) {
	switch algo {
	case pgpHashMD5:
		return md5.New, nil
	case pgpHashSHA1:
		return sha1.New, nil
	case pgpHashSHA256:
		return sha256.New, nil
	case pgpHashSHA224:
		return sha256.New224, nil
	case pgpHashSHA384:
		return sha512.New384, nil
	case pgpHashSHA512:
		return sha512.New, nil
	}
	return nil, fmt.Errorf("pgp: unsupported S2K hash algorithm %d", algo)
}

// pgpS2K implements RFC 4880 §3.7 simple (0), salted (1) and iterated+salted (3).
func pgpS2K(hashAlgo, mode byte, salt []byte, countByte byte, pass []byte, keyLen int) ([]byte, error) {
	newHash, err := pgpNewHash(hashAlgo)
	if err != nil {
		return nil, err
	}
	data := pass
	if mode != 0 {
		data = append(append([]byte{}, salt...), pass...)
	}
	count := len(data)
	if mode == 3 {
		count = (16 + int(countByte&15)) << (uint(countByte>>4) + 6)
		if count < len(data) {
			count = len(data)
		}
	}
	key := make([]byte, 0, keyLen)
	for i := 0; len(key) < keyLen; i++ {
		h := newHash()
		h.Write(make([]byte, i)) // i-th context is preloaded with i zero bytes
		remaining := count
		for remaining > 0 {
			n := len(data)
			if n > remaining {
				n = remaining
			}
			h.Write(data[:n])
			remaining -= n
		}
		key = h.Sum(key)
	}
	return key[:keyLen], nil
}
