package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/shinyaoguri/pochi"
	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/server"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 別の端末からの閲覧 (docs/decisions/0033)。この Mac の中だけの待ち受け (--listen) とは別に、トークンを求める待ち受けを開く。

// defaultLANPort は、別の端末からの閲覧を待ち受ける既定のポート。この Mac の中だけの待ち受け (defaultListen) の次の番号。
const defaultLANPort = 27625

// errNotLoopback は、--listen にこの Mac の外から届くアドレスを渡されたとき。
var errNotLoopback = errors.New("この Mac の外から届くアドレスでは待ち受けません。" +
	"別の端末から見せるなら、sudo pochi lan on で閲覧のトークンを作って公開してください")

// resolveLocal は、ループバックのアドレスだけを受け付ける。この待ち受けは認証を持たないので、外へは広げさせない。
func resolveLocal(address string) (*net.TCPAddr, error) {
	addr, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		return nil, err
	}
	if !addr.IP.IsLoopback() { // アドレスを省いた ":27624" もここに入る
		return nil, errNotLoopback
	}
	return addr, nil
}

// lanTokenPath は、閲覧のトークンの置き場 (隠しユーザーだけが読める)。
func lanTokenPath(l service.Layout) string {
	return filepath.Join(l.SecretsDir, lantoken.FileName)
}

// openLAN は、別の端末から見せるための待ち受けを開く。トークンを読めなければ、待ち受けずに誤りを返す。
// opts には、この Mac の中だけの待ち受けと同じ状態と display/ の出どころを渡す。
func openLAN(deps agentDeps, address, tokenFile string, opts server.Options, logger *log.Logger) (*server.Server, net.Listener, error) {
	if _, err := lantoken.Load(tokenFile); err != nil {
		return nil, nil, err
	}
	// 動いている間にトークンを読めなくなったら、誰も通さなくなる。理由は、変わったときだけ記録する
	tokenErrors := newRepeated(logger, "別の端末からの閲覧を断っています: ", "別の端末からの閲覧を、また受け付けています")
	opts.LAN = &server.LANOptions{
		Token:    lantoken.Open(tokenFile, tokenErrors.report).Token,
		Names:    deps.localNames,
		Renderer: pochi.Renderer(),
	}
	srv, err := server.New(opts)
	if err != nil {
		return nil, nil, err
	}
	listen := deps.listenLAN
	if listen == nil {
		listen = func(address string) (net.Listener, error) { return net.Listen("tcp", address) }
	}
	ln, err := listen(address)
	if err != nil {
		return nil, nil, fmt.Errorf("%s で待ち受けられません: %w", address, err)
	}
	return srv, ln, nil
}

// localNamesTTL は、この Mac の名前を調べ直すまでの間隔。名前は、ほかの Mac と重なると macOS が変えることがある。
const localNamesTTL = 30 * time.Second

// localNames は、この Mac を指す名前 (`<名前>.local` とホスト名) を返す関数を作る。結果は ttl の間使い回す。
func localNames(lookup func() []string, now func() time.Time) func() []string {
	var mu sync.Mutex
	var names []string
	var at time.Time
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		if at.IsZero() || now().Sub(at) >= localNamesTTL {
			names, at = lookup(), now()
		}
		return names
	}
}

// lookupLocalNames は、この Mac の名前を調べる。先頭は、分かれば Bonjour の名前 (`<名前>.local`)。
func lookupLocalNames() []string {
	var names []string
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "LocalHostName").Output(); err == nil {
			if name := strings.TrimSpace(string(out)); name != "" {
				names = append(names, name+".local")
			}
		}
	}
	// 名前が付いている環境 (大学の DNS など) では、その名前でも開けるようにする
	if host, err := os.Hostname(); err == nil && strings.Contains(host, ".") {
		names = append(names, host)
	}
	return names
}
