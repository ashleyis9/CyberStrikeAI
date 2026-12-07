package main

import (
	"context"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"cyberstrike-ai/enhanced/execnode/relay"
	"cyberstrike-ai/enhanced/execnode/tunnel"

	"golang.org/x/sync/errgroup"
)

func cmdRelay(argv []string) error {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	tunnelAddr := fs.String("tunnel", ":7443", "公网 mTLS 监听地址(节点反向拨出到这里)")
	caFile := fs.String("ca", "", "CA 证书(校验节点客户端证书)")
	certFile := fs.String("cert", "", "relay 服务端证书")
	keyFile := fs.String("key", "", "relay 服务端私钥")
	socketPath := fs.String("socket", "/run/cs2k/relay.sock", "loopback unix socket(给 connect 桥)")
	adminAddr := fs.String("admin", "127.0.0.1:7900", "loopback admin API 地址(给 execroute 读节点列表)")
	verbose := fs.Bool("v", false, "打印 yamux 调试日志到 stderr")
	if err := fs.Parse(argv); err != nil {
		return err
	}

	tlsConf, err := tunnel.TLSFiles{CAFile: *caFile, CertFile: *certFile, KeyFile: *keyFile}.ServerTLS()
	if err != nil {
		return err
	}

	var logOut io.Writer
	if *verbose {
		logOut = os.Stderr
	}
	srv := relay.New(logOut)
	srv.R.SetEventHook(func(event, node string) {
		log.Printf("节点 %s: %s", node, event)
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error { return srv.ServeTunnel(gctx, *tunnelAddr, tlsConf) })
	g.Go(func() error { return srv.ServeConnectSocket(gctx, *socketPath) })
	g.Go(func() error { return srv.ServeAdmin(gctx, *adminAddr) })

	log.Printf("cs2k-runner relay 启动: 隧道 %s, socket %s, admin %s", *tunnelAddr, *socketPath, *adminAddr)
	err = g.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}
