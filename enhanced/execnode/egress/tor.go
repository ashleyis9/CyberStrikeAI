package egress

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// torNewnym 向 Tor 控制端口发 SIGNAL NEWNYM 换一条新电路 (= 新出口 IP)。
// 支持无认证或密码认证 (torrc 里配 HashedControlPassword, 这里传对应明文)。
func torNewnym(ctx context.Context, tc TorConfig) error {
	addr := tc.ControlAddr
	if addr == "" {
		addr = "127.0.0.1:9051"
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连 Tor 控制端口失败: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(conn)

	// AUTHENTICATE
	auth := "AUTHENTICATE\r\n"
	if tc.ControlPassword != "" {
		auth = fmt.Sprintf("AUTHENTICATE \"%s\"\r\n", escapeTorStr(tc.ControlPassword))
	}
	if err := torCmd(conn, br, auth); err != nil {
		return fmt.Errorf("Tor 认证失败: %w", err)
	}
	// SIGNAL NEWNYM
	if err := torCmd(conn, br, "SIGNAL NEWNYM\r\n"); err != nil {
		return fmt.Errorf("Tor NEWNYM 失败: %w", err)
	}
	return nil
}

func torCmd(conn net.Conn, br *bufio.Reader, cmd string) error {
	if _, err := conn.Write([]byte(cmd)); err != nil {
		return err
	}
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	line = strings.TrimSpace(line)
	// Tor 控制协议: "250 OK" 为成功。
	if !strings.HasPrefix(line, "250") {
		return fmt.Errorf("Tor 返回: %s", line)
	}
	return nil
}

func escapeTorStr(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
