package main

import (
	"flag"
	"fmt"

	"cyberstrike-ai/enhanced/execnode/tunnel"
)

func cmdGenCA(argv []string) error {
	fs := flag.NewFlagSet("gen-ca", flag.ContinueOnError)
	dir := fs.String("dir", "./pki", "输出目录(写 ca.crt / ca.key)")
	years := fs.Int("years", 10, "有效年数")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if err := tunnel.GenerateCA(*dir, *years); err != nil {
		return err
	}
	fmt.Printf("已生成 CA: %s/ca.crt, %s/ca.key\n", *dir, *dir)
	return nil
}

type sanList []string

func (s *sanList) String() string { return fmt.Sprint([]string(*s)) }
func (s *sanList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func cmdGenCert(argv []string) error {
	fs := flag.NewFlagSet("gen-cert", flag.ContinueOnError)
	dir := fs.String("dir", "./pki", "输出目录")
	caCrt := fs.String("ca-crt", "./pki/ca.crt", "CA 证书")
	caKey := fs.String("ca-key", "./pki/ca.key", "CA 私钥")
	cn := fs.String("cn", "", "证书 CN(relay 用 relay; 节点用节点名)")
	server := fs.Bool("server", false, "签发服务端证书(relay); 否则签发客户端证书(节点)")
	years := fs.Int("years", 5, "有效年数")
	var sans sanList
	fs.Var(&sans, "san", "服务端证书的 SAN(主机名/IP, 可多次); relay 必填, 供节点校验")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if *cn == "" {
		return fmt.Errorf("--cn 不能为空")
	}
	if err := tunnel.GenerateCert(*dir, *caCrt, *caKey, *cn, sans, *server, *years); err != nil {
		return err
	}
	role := "节点(客户端)"
	prefix := *cn
	if *server {
		role = "relay(服务端)"
		prefix = "relay"
	}
	fmt.Printf("已签发%s证书: %s/%s.crt, %s/%s.key\n", role, *dir, prefix, *dir, prefix)
	return nil
}
