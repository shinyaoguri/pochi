package dist

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// SignatureNamespace は、リリースの署名 (`ssh-keygen -Y sign -n <名前空間>`) の名前空間 (docs/decisions/0045)。
// ほかの用途で同じ鍵が署名したもの (git のコミットなど) を、リリースの署名として受け付けないためのもの。
const SignatureNamespace = "pochi-release"

// trustedSigners は、リリースの署名を確かめる公開鍵の一覧 (OpenSSH の allowed_signers の書式)。
// scripts/sign-release.sh と scripts/verify-release.sh も同じファイルで確かめる。鍵の入れ替えは docs/decisions/0045。
//
//go:embed allowed_signers
var trustedSigners []byte

// TrustedKeys は、pochi に埋め込んだ、リリースの署名を確かめる公開鍵を返す。
func TrustedKeys() ([]ed25519.PublicKey, error) {
	return ParseAllowedSigners(trustedSigners, SignatureNamespace)
}

// ParseAllowedSigners は、OpenSSH の allowed_signers の書式 (`<principal> [<options>] ssh-ed25519 <base64> [<comment>]`) から、
// namespace の署名を確かめてよい ed25519 の公開鍵を取り出す。空行と `#` で始まる行は飛ばす。
// options に namespaces= があり、namespace を含まない鍵は使わない (ssh-keygen -Y verify と同じ)。
// ed25519 でない鍵・読めない行は誤りにする (黙って飛ばすと、鍵を足したつもりで効いていないことに気付けない)。
func ParseAllowedSigners(data []byte, namespace string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("dist: allowed_signers の %d 行目を読めない", n)
		}
		rest := fields[1:]
		allowed := true
		if !strings.HasPrefix(rest[0], "ssh-") {
			allowed = namespaceAllowed(rest[0], namespace)
			rest = rest[1:]
		}
		if len(rest) < 2 || rest[0] != "ssh-ed25519" {
			return nil, fmt.Errorf("dist: allowed_signers の %d 行目は ssh-ed25519 の鍵ではない", n)
		}
		key, err := parseED25519Blob(rest[1])
		if err != nil {
			return nil, fmt.Errorf("dist: allowed_signers の %d 行目: %w", n, err)
		}
		if allowed {
			keys = append(keys, key)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("dist: allowed_signers を読めない: %w", err)
	}
	return keys, nil
}

// namespaceAllowed は、allowed_signers の options (`a,b="c,d"` の形) が namespace の署名を許すかを返す。
// namespaces= が無ければ、どの名前空間も許す。
func namespaceAllowed(options, namespace string) bool {
	for _, opt := range splitOptions(options) {
		value, ok := strings.CutPrefix(opt, "namespaces=")
		if !ok {
			continue
		}
		for _, ns := range strings.Split(strings.Trim(value, `"`), ",") {
			if ns == namespace {
				return true
			}
		}
		return false
	}
	return true
}

// splitOptions は options を `,` で分ける。二重引用符の中の `,` では分けない。
func splitOptions(s string) []string {
	var out []string
	quoted := false
	start := 0
	for i, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// parseED25519Blob は、公開鍵の base64 (`ssh-ed25519 <ここ>`) を読む。
func parseED25519Blob(b64 string) (ed25519.PublicKey, error) {
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, errors.New("公開鍵の base64 を読めない")
	}
	return parseED25519Key(blob)
}

// parseED25519Key は、SSH の公開鍵の書式 (string "ssh-ed25519"・string 32 バイト) を読む。
func parseED25519Key(blob []byte) (ed25519.PublicKey, error) {
	r := sshReader{b: blob}
	kind := r.str()
	key := r.str()
	if r.err != nil || len(r.b) != 0 || string(kind) != "ssh-ed25519" || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("ssh-ed25519 の公開鍵ではない")
	}
	return ed25519.PublicKey(key), nil
}

const (
	sshsigMagic   = "SSHSIG"
	sshsigVersion = 1
	sshsigBegin   = "-----BEGIN SSH SIGNATURE-----"
	sshsigEnd     = "-----END SSH SIGNATURE-----"
)

// VerifySSHSignature は、OpenSSH の署名 (`ssh-keygen -Y sign` の出力。PROTOCOL.sshsig) armored が、
// keys のどれかで、namespace の名前空間で message に付けたものかを確かめる。
// 合わなければ ErrBroken (署名が無い・壊れている・知らない鍵・名前空間が違う・中身が違う)。
func VerifySSHSignature(keys []ed25519.PublicKey, namespace string, message, armored []byte) error {
	broken := func(format string, a ...any) error {
		return fmt.Errorf("dist: %s の署名: "+format+": %w", append(append([]any{SumsName}, a...), ErrBroken)...)
	}
	if len(keys) == 0 {
		return broken("確かめる公開鍵がこの pochi に無い")
	}
	blob, err := dearmor(armored)
	if err != nil {
		return broken("%v", err)
	}
	r := sshReader{b: blob}
	magic := r.raw(len(sshsigMagic))
	version := r.u32()
	pub := r.str()
	ns := r.str()
	reserved := r.str()
	hashAlg := r.str()
	sig := r.str()
	if r.err != nil || len(r.b) != 0 || string(magic) != sshsigMagic {
		return broken("書式を読めない")
	}
	if version != sshsigVersion {
		return broken("版 %d は読めない", version)
	}
	if string(ns) != namespace {
		return broken("名前空間が %q で、%q ではない", ns, namespace)
	}
	key, err := parseED25519Key(pub)
	if err != nil {
		return broken("%v", err)
	}
	trusted := false
	for _, k := range keys {
		if k.Equal(key) {
			trusted = true
			break
		}
	}
	if !trusted {
		return broken("この pochi が信頼する鍵ではない")
	}
	sr := sshReader{b: sig}
	sigKind := sr.str()
	sigBytes := sr.str()
	if sr.err != nil || len(sr.b) != 0 || string(sigKind) != "ssh-ed25519" || len(sigBytes) != ed25519.SignatureSize {
		return broken("ssh-ed25519 の署名ではない")
	}
	var digest []byte
	switch string(hashAlg) {
	case "sha512":
		d := sha512.Sum512(message)
		digest = d[:]
	case "sha256":
		d := sha256.Sum256(message)
		digest = d[:]
	default:
		return broken("ハッシュ %q は扱えない", hashAlg)
	}
	var signed bytes.Buffer
	signed.WriteString(sshsigMagic)
	writeString(&signed, ns)
	writeString(&signed, reserved)
	writeString(&signed, hashAlg)
	writeString(&signed, digest)
	if !ed25519.Verify(key, signed.Bytes(), sigBytes) {
		return broken("中身と合わない")
	}
	return nil
}

// dearmor は、`-----BEGIN SSH SIGNATURE-----` と `-----END SSH SIGNATURE-----` に挟まれた base64 を読む。
func dearmor(armored []byte) ([]byte, error) {
	text := strings.TrimSpace(strings.ReplaceAll(string(armored), "\r\n", "\n"))
	body, ok := strings.CutPrefix(text, sshsigBegin)
	if !ok {
		return nil, errors.New("SSH SIGNATURE の始まりが無い")
	}
	body, ok = strings.CutSuffix(body, sshsigEnd)
	if !ok {
		return nil, errors.New("SSH SIGNATURE の終わりが無い")
	}
	blob, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
	if err != nil {
		return nil, errors.New("base64 を読めない")
	}
	return blob, nil
}

// sshReader は、SSH の書式 (RFC 4251 の uint32 と string) を順に読む。途中で足りなくなったら err を立て、以降は空を返す。
type sshReader struct {
	b   []byte
	err error
}

func (r *sshReader) raw(n int) []byte {
	if r.err != nil || len(r.b) < n {
		r.err = errors.New("短すぎる")
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *sshReader) u32() uint32 {
	b := r.raw(4)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint32(b)
}

func (r *sshReader) str() []byte {
	n := r.u32()
	if r.err != nil || uint64(n) > uint64(len(r.b)) {
		r.err = errors.New("短すぎる")
		return nil
	}
	return r.raw(int(n))
}

func writeString(w *bytes.Buffer, s []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	w.Write(n[:])
	w.Write(s)
}
