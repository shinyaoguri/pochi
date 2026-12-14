package dist

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func sshString(b []byte) []byte {
	var out bytes.Buffer
	writeString(&out, b)
	return out.Bytes()
}

func publicBlob(pub ed25519.PublicKey) []byte {
	return append(sshString([]byte("ssh-ed25519")), sshString(pub)...)
}

// signSSH は、ssh-keygen -Y sign と同じ書式 (PROTOCOL.sshsig・sha512) で message に署名する。
func signSSH(priv ed25519.PrivateKey, namespace string, message []byte) []byte {
	digest := sha512.Sum512(message)
	var signed bytes.Buffer
	signed.WriteString(sshsigMagic)
	writeString(&signed, []byte(namespace))
	writeString(&signed, nil)
	writeString(&signed, []byte("sha512"))
	writeString(&signed, digest[:])
	sig := ed25519.Sign(priv, signed.Bytes())

	var blob bytes.Buffer
	blob.WriteString(sshsigMagic)
	var v [4]byte
	binary.BigEndian.PutUint32(v[:], sshsigVersion)
	blob.Write(v[:])
	writeString(&blob, publicBlob(priv.Public().(ed25519.PublicKey)))
	writeString(&blob, []byte(namespace))
	writeString(&blob, nil)
	writeString(&blob, []byte("sha512"))
	writeString(&blob, append(sshString([]byte("ssh-ed25519")), sshString(sig)...))

	b64 := base64.StdEncoding.EncodeToString(blob.Bytes())
	var out strings.Builder
	out.WriteString(sshsigBegin + "\n")
	for len(b64) > 70 {
		out.WriteString(b64[:70] + "\n")
		b64 = b64[70:]
	}
	out.WriteString(b64 + "\n" + sshsigEnd + "\n")
	return []byte(out.String())
}

func TestVerifySSHSignature(t *testing.T) {
	key := newKey(t)
	pub := key.Public().(ed25519.PublicKey)
	msg := []byte("abc  pochi-macos-arm64.tar.gz\n")
	sig := signSSH(key, SignatureNamespace, msg)
	if err := VerifySSHSignature([]ed25519.PublicKey{newKey(t).Public().(ed25519.PublicKey), pub}, SignatureNamespace, msg, sig); err != nil {
		t.Fatalf("正しい署名を受け付けない: %v", err)
	}
	bad := []struct {
		name string
		keys []ed25519.PublicKey
		ns   string
		msg  []byte
		sig  []byte
	}{
		{"鍵が無い", nil, SignatureNamespace, msg, sig},
		{"知らない鍵", []ed25519.PublicKey{newKey(t).Public().(ed25519.PublicKey)}, SignatureNamespace, msg, sig},
		{"名前空間が違う", []ed25519.PublicKey{pub}, "file", msg, sig},
		{"中身が違う", []ed25519.PublicKey{pub}, SignatureNamespace, []byte("abd  pochi-macos-arm64.tar.gz\n"), sig},
		{"armor が無い", []ed25519.PublicKey{pub}, SignatureNamespace, msg, []byte("AAAA")},
		{"後ろが切れている", []ed25519.PublicKey{pub}, SignatureNamespace, msg, sig[:len(sig)/2]},
		{"空", []ed25519.PublicKey{pub}, SignatureNamespace, msg, nil},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			if err := VerifySSHSignature(tt.keys, tt.ns, tt.msg, tt.sig); !errors.Is(err, ErrBroken) {
				t.Errorf("誤り = %v", err)
			}
		})
	}
}

func TestParseAllowedSigners(t *testing.T) {
	a := newKey(t).Public().(ed25519.PublicKey)
	b := newKey(t).Public().(ed25519.PublicKey)
	c := newKey(t).Public().(ed25519.PublicKey)
	line := func(opts string, k ed25519.PublicKey) string {
		return "pochi-release " + opts + " ssh-ed25519 " + base64.StdEncoding.EncodeToString(publicBlob(k)) + " comment here\n"
	}
	data := "# コメント\n\n" + line(`namespaces="pochi-release"`, a) + line("", b) + line(`cert-authority,namespaces="git,file"`, c)
	keys, err := ParseAllowedSigners([]byte(data), SignatureNamespace)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || !keys[0].Equal(a) || !keys[1].Equal(b) {
		t.Errorf("鍵 = %d 個 (名前空間を許さない鍵を入れた・許す鍵を落とした)", len(keys))
	}
	for name, bad := range map[string]string{
		"rsa の鍵":     "pochi-release ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ\n",
		"base64 でない": "pochi-release ssh-ed25519 !!!\n",
		"鍵が無い":       "pochi-release\n",
		"種類と中身が違う":   "pochi-release ssh-ed25519 " + base64.StdEncoding.EncodeToString(sshString([]byte("ssh-rsa"))) + "\n",
	} {
		if _, err := ParseAllowedSigners([]byte(bad), SignatureNamespace); err == nil {
			t.Errorf("%s を読めてしまう", name)
		}
	}
}

// 埋め込んだ一覧は、読めること (鍵の数は問わない。鍵を足すのは人の作業。docs/decisions/0045)。
func TestTrustedKeysParse(t *testing.T) {
	if _, err := TrustedKeys(); err != nil {
		t.Fatalf("埋め込んだ allowed_signers を読めない: %v", err)
	}
}

// 本物の ssh-keygen が作った署名と鍵を読めること (書式の取り違えに気付くため)。ssh-keygen が無ければ飛ばす。
func TestVerifyWithSSHKeygen(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen が無い")
	}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "key")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", keyPath).CombinedOutput(); err != nil {
		t.Fatalf("鍵を作れない: %v\n%s", err, out)
	}
	sums := filepath.Join(dir, "SHA256SUMS")
	msg := []byte(strings.Repeat("a", 64) + "  pochi-macos-arm64.tar.gz\n")
	if err := os.WriteFile(sums, msg, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(keygen, "-Y", "sign", "-n", SignatureNamespace, "-f", keyPath, sums).CombinedOutput(); err != nil {
		t.Fatalf("署名できない: %v\n%s", err, out)
	}
	sig, err := os.ReadFile(sums + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	pubLine, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := ParseAllowedSigners([]byte(`pochi-release namespaces="pochi-release" `+string(pubLine)), SignatureNamespace)
	if err != nil || len(keys) != 1 {
		t.Fatalf("公開鍵を読めない: %d 個, %v", len(keys), err)
	}
	if err := VerifySSHSignature(keys, SignatureNamespace, msg, sig); err != nil {
		t.Fatalf("ssh-keygen の署名を受け付けない: %v", err)
	}
	if err := VerifySSHSignature(keys, SignatureNamespace, append(msg, '\n'), sig); !errors.Is(err, ErrBroken) {
		t.Errorf("中身を変えても通る: %v", err)
	}
	// 逆向き: Go の signSSH の出力を ssh-keygen が受け付けること (テストの署名が本物と同じ書式であることの確かめ)
	priv := newKey(t)
	goSig := filepath.Join(dir, "go.sig")
	if err := os.WriteFile(goSig, signSSH(priv, SignatureNamespace, msg), 0o600); err != nil {
		t.Fatal(err)
	}
	signers := filepath.Join(dir, "allowed_signers")
	entry := "pochi-release ssh-ed25519 " + base64.StdEncoding.EncodeToString(publicBlob(priv.Public().(ed25519.PublicKey))) + "\n"
	if err := os.WriteFile(signers, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(keygen, "-Y", "verify", "-f", signers, "-I", "pochi-release", "-n", SignatureNamespace, "-s", goSig)
	cmd.Stdin = bytes.NewReader(msg)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("ssh-keygen が Go の署名を受け付けない: %v\n%s", err, out)
	}
}
