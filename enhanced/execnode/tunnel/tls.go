// Package tunnel 实现执行节点与 VPS relay 之间的"反向拨出 + mTLS + yamux 多路复用"通道。
//
// 安全模型(阶段九需求1/5):
//   - 节点**只出站**拨到 relay 的公网 mTLS 端口, 本机零入站监听口。
//   - 双向 mTLS: relay 与节点各持一张由同一红队自建 CA 签发的证书, 互相校验证书链。
//   - 单条外出连接上用 yamux 多路复用: 节点开 1 条控制流上报身份/心跳,
//     relay 按需开多条数据流, 每条数据流承载一个 MCP 会话(节点作 MCP server 应答)。
package tunnel

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
)

// TLSFiles 指向一方的证书材料路径。
type TLSFiles struct {
	CAFile   string // 签发双方证书的 CA(校验对端用)
	CertFile string // 本方证书
	KeyFile  string // 本方私钥
}

// ServerTLS 构造 relay(服务端)的 mTLS 配置: 强制校验客户端证书。
func (f TLSFiles) ServerTLS() (*tls.Config, error) {
	cert, pool, err := f.load()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert, // 无有效客户端证书直接握手失败
		MinVersion:   tls.VersionTLS13,
	}, nil
}

// ClientTLS 构造节点(客户端)的 mTLS 配置: 校验 relay 服务端证书。
// serverName 用于校验 relay 证书的 SAN/CN; 传空则用拨号地址的主机名。
func (f TLSFiles) ClientTLS(serverName string) (*tls.Config, error) {
	cert, pool, err := f.load()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   serverName,
		MinVersion:   tls.VersionTLS13,
	}, nil
}

func (f TLSFiles) load() (tls.Certificate, *x509.CertPool, error) {
	cert, err := tls.LoadX509KeyPair(f.CertFile, f.KeyFile)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("加载证书/私钥失败: %w", err)
	}
	caPEM, err := os.ReadFile(f.CAFile)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("读取 CA 失败: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return tls.Certificate{}, nil, fmt.Errorf("CA 文件无有效证书: %s", f.CAFile)
	}
	return cert, pool, nil
}

// PeerCommonName 从 mTLS 握手后的连接里取对端证书 CN(= 节点名)。
// relay 用它作节点身份(与指纹一起), 而非信任节点自报的名字。
func PeerCommonName(state tls.ConnectionState) string {
	if len(state.PeerCertificates) == 0 {
		return ""
	}
	return state.PeerCertificates[0].Subject.CommonName
}

// PeerFingerprint 返回对端叶子证书的 SHA-256 指纹(十六进制)。
func PeerFingerprint(state tls.ConnectionState) string {
	if len(state.PeerCertificates) == 0 {
		return ""
	}
	return certFingerprint(state.PeerCertificates[0])
}
