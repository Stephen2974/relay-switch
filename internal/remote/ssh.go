// Package remote manages pinned SSH sessions. It never invokes a local shell,
// executes remote commands or consults ambient SSH configuration.
package remote

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Server is private vault data. Never return it directly from an API endpoint.
type Server struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Auth        string `json:"auth"`
	KeyPath     string `json:"keyPath"`
	Password    string `json:"password"`
	Passphrase  string `json:"passphrase"`
	Fingerprint string `json:"fingerprint"`
	TunnelPort  int    `json:"tunnelPort"`
}

const (
	maxFile        = 256 << 10
	connectTimeout = 15 * time.Second
)

// Authentication failures require human intervention. Retrying them risks
// locking out an account or repeatedly prompting a hardware-backed agent.
type authError string

func (e authError) Error() string { return string(e) }

var (
	errTimeout    = errors.New("SSH 操作超时，请检查网络和远端配置状态。")
	errCancelled  = errors.New("SSH 操作已取消。")
	errConnection = errors.New("SSH 连接失败或中断，请检查网络、地址和端口。")
)

func contextErr(ctx context.Context) error {
	switch ctx.Err() {
	case context.Canceled:
		return errCancelled
	case context.DeadlineExceeded:
		return errTimeout
	}
	return nil
}

func localKey(name, passphrase string) (ssh.Signer, error) {
	if name == "" || strings.HasPrefix(strings.ReplaceAll(name, "\\", "/"), "//") {
		return nil, authError("请指定本机上的 SSH 私钥文件。")
	}
	if strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, authError("无法找到本机主目录，请提供完整的私钥路径。")
		}
		name = filepath.Join(home, name[2:])
	}
	unreadable := authError("无法读取 SSH 私钥，请检查本机路径、格式和私钥口令。")
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, authError("找不到本机 SSH 私钥文件，请检查路径。")
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, unreadable
	}
	defer file.Close()
	block, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return nil, unreadable
	}
	if len(block) > maxFile {
		return nil, authError("SSH 私钥文件过大。")
	}
	var signer ssh.Signer
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(block, []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(block)
	}
	if err != nil {
		return nil, unreadable
	}
	return signer, nil
}

// credentials returns only the selected method. The agent socket, if needed,
// remains open for signing during the handshake and is never forwarded.
func credentials(ctx context.Context, s Server) (ssh.AuthMethod, func(), error) {
	nop := func() {}
	switch s.Auth {
	case "password":
		if s.Password == "" {
			return nil, nop, authError("请填写 SSH 登录密码。")
		}
		return ssh.Password(s.Password), nop, nil
	case "key":
		signer, err := localKey(s.KeyPath, s.Passphrase)
		if err != nil {
			return nil, nop, err
		}
		return ssh.PublicKeys(signer), nop, nil
	case "agent":
		sock, err := dialAgent(ctx)
		if err != nil {
			return nil, nop, authError("无法连接本机 SSH Agent，请确认代理服务已启动。")
		}
		stop := context.AfterFunc(ctx, func() { sock.Close() })
		closeAgent := func() { stop(); sock.Close() }
		signers, err := agent.NewClient(sock).Signers()
		if err != nil || len(signers) == 0 {
			closeAgent()
			return nil, nop, authError("本机 SSH Agent 中没有可用的密钥。")
		}
		return ssh.PublicKeys(signers...), closeAgent, nil
	default:
		return nil, nop, authError("不支持该 SSH 认证方式。")
	}
}

// The deadline governs dialing, handshake and authentication only. An
// established tunnel owns the connection independently of the HTTP request.
func handshake(ctx context.Context, host string, port int, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, channels, requests, err := ssh.NewClientConn(conn, address, cfg)
	if !stop() || ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return ssh.NewClient(c, channels, requests), nil
}

// Probe performs key exchange only. The callback deliberately terminates the
// handshake before an authentication request or any credentials can be sent.
func Probe(ctx context.Context, host string, port int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var fingerprint string
	client, _ := handshake(ctx, host, port, &ssh.ClientConfig{
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint = ssh.FingerprintSHA256(key)
			return errors.New("仅获取主机指纹")
		},
	})
	if client != nil {
		client.Close()
	}
	if err := contextErr(ctx); err != nil {
		return "", err
	}
	if fingerprint == "" {
		return "", errors.New("无法获取 SSH 主机指纹，请检查服务器地址和端口。")
	}
	return fingerprint, nil
}

func connect(ctx context.Context, s Server) (*ssh.Client, error) {
	if s.Fingerprint == "" {
		return nil, authError("请先核对并确认 SSH 主机指纹。")
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	method, cleanup, err := credentials(ctx, s)
	defer cleanup()
	if err != nil {
		if cause := contextErr(ctx); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	// Capture only the pin. The SSH library can retain this callback for rekey.
	pin := s.Fingerprint
	const changed = authError("SSH 主机指纹与记录不符，已终止连接。请通过可信渠道重新核对。")
	client, err := handshake(ctx, s.Host, s.Port, &ssh.ClientConfig{
		User: s.Username,
		Auth: []ssh.AuthMethod{method},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if subtle.ConstantTimeCompare([]byte(pin), []byte(ssh.FingerprintSHA256(key))) != 1 {
				return changed
			}
			return nil
		},
	})
	if err == nil {
		return client, nil
	}
	if cause := contextErr(ctx); cause != nil {
		return nil, cause
	}
	if errors.Is(err, changed) {
		return nil, changed
	}
	if strings.Contains(err.Error(), "unable to authenticate") {
		return nil, authError("SSH 认证失败，请核对用户名、密码或密钥。")
	}
	return nil, errConnection
}
