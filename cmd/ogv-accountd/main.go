// ogv-accountd serves the OpenGV account and device directory.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"opengv/internal/account"
)

var version = "dev"

const turnBandwidthEnv = "OGV_TURN_BANDWIDTH_ARG"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "ogv-accountd:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：ogv-accountd serve | add-user（子命令 --help 查看选项）")
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(out)
	data := f.String("data-dir", "", "账户数据库目录（必填）")
	switch args[0] {
	case "version":
		fmt.Fprintln(out, version)
		return nil
	case "serve":
		modules := moduleFlags(f)
		addr := f.String("listen", "127.0.0.1:8443", "监听地址")
		cert := f.String("tls-cert", "", "TLS 证书链文件")
		key := f.String("tls-key", "", "TLS 私钥文件")
		dev := f.Bool("dev-http", false, "仅在字面回环 IP 上启用本机开发 HTTP")
		adminUser := f.String("admin-user", "", "独立 Web 管理员用户名")
		adminPasswordFile := f.String("admin-password-file", "", "初始 Web 管理员密码文件（后台改密后优先使用数据目录中的验证记录）")
		turnSecretFile := f.String("turn-secret-file", "", "TURN REST HMAC 密钥文件")
		// The optional systemd EnvironmentFile supplies one literal coturn flag.
		// Keep the broker ExecStart stable for existing migration/rollback checks.
		defaultBPS := "0"
		turnArg, fromDeployment := os.LookupEnv(turnBandwidthEnv)
		if fromDeployment {
			value, ok := strings.CutPrefix(turnArg, "--max-bps=")
			if !ok {
				return fmt.Errorf("%s 须为单个 --max-bps=N 参数", turnBandwidthEnv)
			}
			if _, err := account.ParseRelayBandwidth(value); err != nil {
				return err
			}
			defaultBPS = value
		}
		maxBPS := f.String("max-bps", defaultBPS, "每方向 B/s，内置按账号共享（默认 1500000），外部对应 coturn max-bps（默认 0 不宣告）；125000..25000000")
		checkBandwidth := f.Bool("check-relay-bandwidth", false, "仅校验并显示中转带宽，不打开数据库或监听端口")
		qrLogin := f.Bool("enable-qr-login", false, "启用手机确认的短期扫码登录（默认关闭）")
		guestDesktop := f.Bool("enable-guest-desktop", true, "允许未登录客户端通过设备 ID 接收（默认开启）")
		allowReg := f.Bool("allow-registration", false, "允许任何人自助注册账户（默认关闭；仅在受控环境中启用）")
		captchaSceneID := f.String("captcha-scene-id", "", "阿里云验证码2.0场景ID（开启后注册接口强制要求验证码，留空则不启用）")
		captchaKeyID := f.String("captcha-access-key-id", "", "阿里云 RAM AccessKeyID，需有 captcha:VerifyIntelligentCaptcha 权限")
		captchaKeySecret := f.String("captcha-access-key-secret", "", "阿里云 RAM AccessKeySecret")
		smtpHost := f.String("smtp-host", "", "找回密码邮件的 SMTP 服务器，如 smtp.gmail.com（留空则不开启找回密码）")
		smtpPort := f.Int("smtp-port", 587, "SMTP 端口：587 为 STARTTLS，465 为直接 TLS")
		smtpUser := f.String("smtp-user", "", "SMTP 登录账号，如 Gmail 地址")
		smtpPasswordFile := f.String("smtp-password-file", "", "SMTP 密码文件（Gmail 请用应用专用密码）")
		mailFrom := f.String("mail-from", "", "找回密码邮件的发件人（启用 SMTP 时必填）")
		riskProxy := f.Bool("trust-loopback-risk-proxy", false, "仅在可信回环反代覆盖 X-Real-IP 时，从该地址执行 IP 风控（默认关闭）")
		profileProxy := f.Bool("trust-loopback-profile-proxy", false, "仅在可信回环反代覆盖 X-Real-IP 时，用该地址记录设备心跳（默认关闭）")
		if err := parseFlags(f, args[1:]); err != nil {
			return err
		}
		if err := modules.validate(f, maxBPS, fromDeployment); err != nil {
			return err
		}
		if fromDeployment && *maxBPS != defaultBPS {
			return fmt.Errorf("--max-bps 与 %s 中的 coturn 配置不同", turnBandwidthEnv)
		}
		limit, err := account.ParseRelayBandwidth(*maxBPS)
		if err != nil {
			return err
		}
		if *checkBandwidth {
			fmt.Fprintf(out, "max-bps=%s B/s; receiver grant=%d kbit/s (0 = not announced)\n", *maxBPS, limit.Kbps())
			return nil
		}
		return serveConfigured(ctx, *data, *addr, *cert, *key, *dev, adminOptions{
			relayBandwidth: limit,
			modules:        *modules,
			user:           *adminUser, passwordFile: *adminPasswordFile, turnSecretFile: *turnSecretFile,
			qrLogin: *qrLogin, guestDesktop: *guestDesktop, allowRegistration: *allowReg, trustProfileLoopbackProxy: *profileProxy, trustRiskLoopbackProxy: *riskProxy,
			captchaSceneID: *captchaSceneID, captchaKeyID: *captchaKeyID, captchaKeySecret: *captchaKeySecret,
			smtpHost: *smtpHost, smtpPort: *smtpPort, smtpUser: *smtpUser, smtpPasswordFile: *smtpPasswordFile, mailFrom: *mailFrom,
		}, out)
	case "add-user":
		user := f.String("user", "", "要开通的账户用户名")
		fromStdin := f.Bool("password-stdin", false, "从标准输入读取一行密码")
		if err := parseFlags(f, args[1:]); err != nil {
			return err
		}
		if *user == "" || !*fromStdin || *data == "" {
			return errors.New("add-user 需要 --data-dir、--user 和 --password-stdin")
		}
		pw, err := readAdminPassword(in)
		if err != nil {
			return err
		}
		db, err := account.OpenServer(*data)
		if err != nil {
			return err
		}
		defer db.Close()
		if err := db.AddUser(*user, pw); err != nil {
			return err
		}
		fmt.Fprintln(out, "账户已开通。")
		return nil
	default:
		return errors.New("未知子命令；可用命令：serve、add-user、version")
	}
}

func parseFlags(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("存在多余的位置参数")
	}
	return nil
}

func readAdminPassword(in io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(in, 131))
	defer clear(b)
	if err != nil || len(b) > 130 {
		return "", errors.New("请从标准输入传入一行 12–128 字节的账户密码")
	}
	p := strings.TrimSuffix(string(b), "\n")
	p = strings.TrimSuffix(p, "\r")
	if len(p) < 12 || len(p) > 128 || strings.ContainsAny(p, "\r\n") {
		return "", errors.New("请从标准输入传入一行 12–128 字节的账户密码")
	}
	return p, nil
}

type adminOptions struct {
	modules                            modules
	user, passwordFile, turnSecretFile string
	guestDesktop                       bool
	qrLogin                            bool
	allowRegistration                  bool
	trustProfileLoopbackProxy          bool
	trustRiskLoopbackProxy             bool
	relayBandwidth                     account.RelayBandwidth
	// Aliyun ESA CAPTCHA (optional; leave captchaSceneID empty to disable)
	captchaSceneID, captchaKeyID, captchaKeySecret string
	// SMTP for password-reset codes (optional; empty smtpHost disables)
	smtpHost, smtpUser, smtpPasswordFile, mailFrom string
	smtpPort                                       int
}

func readSecretFile(path string, min, max int) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("凭证路径须指向普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(max+3)))
	defer clear(raw)
	if err != nil || len(raw) > max+2 {
		return "", errors.New("凭证文件长度超出限制")
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if len(value) < min || len(value) > max || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("凭证文件须为单行且长度有效")
	}
	return value, nil
}

func serve(ctx context.Context, data, addr, cert, key string, dev bool, out io.Writer) error {
	return serveConfigured(ctx, data, addr, cert, key, dev, adminOptions{}, out)
}

func serveConfigured(ctx context.Context, data, addr, cert, key string, dev bool, admin adminOptions, out io.Writer) error {
	// Never bake a deployment domain into the binary or use the private
	// SMTP login as the public sender. Validate before opening storage.
	if admin.smtpHost != "" && strings.TrimSpace(admin.mailFrom) == "" {
		return errors.New("启用 SMTP 时请通过 --mail-from 指定已验证的发件地址")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	if dev {
		ip, _ := netip.ParseAddr(host)
		if !ip.IsLoopback() || cert != "" || key != "" {
			return errors.New("开发 HTTP 仅允许字面回环 IP，且不与 TLS 参数混用")
		}
	} else if cert == "" || key == "" {
		return errors.New("请指定 --tls-cert 和 --tls-key；本机开发可显式使用 --dev-http")
	}
	var tlsConfig *tls.Config
	if !dev {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	db, err := account.OpenServerWithRelayBandwidth(data, admin.relayBandwidth)
	if err != nil {
		return err
	}
	defer db.Close()
	db.TrustProfileLoopbackProxy(admin.trustProfileLoopbackProxy)
	db.TrustRiskLoopbackProxy(admin.trustRiskLoopbackProxy)
	if admin.qrLogin {
		if err := db.EnableQRLogin(); err != nil {
			return err
		}
	}
	if admin.guestDesktop {
		if err := db.EnableGuestDesktop(); err != nil {
			return err
		}
	}
	if admin.allowRegistration {
		db.OpenRegistration()
	}
	if admin.captchaSceneID != "" {
		if admin.captchaKeyID == "" || admin.captchaKeySecret == "" {
			return errors.New("启用验证码需要同时指定 --captcha-access-key-id 和 --captcha-access-key-secret")
		}
		db.ConfigureCaptcha(account.CaptchaConfig{
			SceneID:         admin.captchaSceneID,
			AccessKeyID:     admin.captchaKeyID,
			AccessKeySecret: admin.captchaKeySecret,
		})
	}
	if admin.smtpHost != "" {
		if (admin.smtpUser == "") != (admin.smtpPasswordFile == "") {
			return errors.New("SMTP 登录需要同时指定 --smtp-user 和 --smtp-password-file")
		}
		var password string
		if admin.smtpPasswordFile != "" {
			if password, err = readSecretFile(admin.smtpPasswordFile, 8, 512); err != nil {
				return fmt.Errorf("读取 SMTP 密码：%w", err)
			}
			password = strings.ReplaceAll(password, " ", "") // Gmail shows app passwords in groups of four
		}
		mailer, err := account.NewSMTPMailer(account.SMTPConfig{
			Host: admin.smtpHost, Port: admin.smtpPort, Username: admin.smtpUser, Password: password, From: admin.mailFrom,
		})
		if err != nil {
			return err
		}
		db.ConfigurePasswordReset(mailer)
	}
	var turnSecret []byte
	if admin.user != "" || admin.passwordFile != "" || admin.turnSecretFile != "" {
		if admin.user == "" || admin.passwordFile == "" || admin.turnSecretFile == "" {
			return errors.New("管理后台需要同时指定 --admin-user、--admin-password-file 和 --turn-secret-file")
		}
		password, err := readSecretFile(admin.passwordFile, 12, 128)
		if err != nil {
			return fmt.Errorf("读取管理密码：%w", err)
		}
		secret, err := readSecretFile(admin.turnSecretFile, 32, 512)
		if err != nil {
			return fmt.Errorf("读取 TURN REST 密钥：%w", err)
		}
		if err := db.ConfigureAdmin(admin.user, password, []byte(secret)); err != nil {
			return err
		}
		turnSecret = []byte(secret)
		defer clear(turnSecret)
	}
	handler, stopModules, err := admin.modules.start(db, turnSecret)
	if err != nil {
		return err
	}
	defer stopModules()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	logger := log.New(out, "accountd: ", log.LstdFlags)
	stopHistory, err := db.StartMetricHistory(ctx, func(err error) {
		logger.Printf("metric history: %v", err)
	})
	if err != nil {
		return err
	}
	defer stopHistory()
	server := &http.Server{
		Handler: handler, TLSConfig: tlsConfig, ErrorLog: logger,
		ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	errCh := make(chan error, 1)
	if dev {
		fmt.Fprintf(out, "OpenGV account listening on http://%s (loopback development)\n", ln.Addr())
		go func() { errCh <- server.Serve(ln) }()
	} else {
		fmt.Fprintf(out, "OpenGV account listening on https://%s\n", ln.Addr())
		go func() { errCh <- server.ServeTLS(ln, "", "") }()
	}
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
	}
	return nil
}
