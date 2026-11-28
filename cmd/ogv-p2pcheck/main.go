// ogv-p2pcheck measures a WebRTC path between two paired OpenGV devices.
// It does not start a remote-control or signaling listener.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	"opengv/internal/nat"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "p2pcheck:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errors.New("choose keygen, offer or answer")
	}
	command := args[0]
	switch command {
	case "help", "--help", "-h":
		usage(stdout)
		return nil
	case "keygen":
		flags := flag.NewFlagSet(command, flag.ContinueOnError)
		flags.SetOutput(stderr)
		path := flags.String("out", "", "new private pairing-key file")
		if err := flags.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if *path == "" || flags.NArg() != 0 {
			return errors.New("keygen requires -out")
		}
		key, err := nat.GenerateProbeKey()
		if err != nil {
			return err
		}
		if err := writeNew(*path, nat.FormatProbeKey(key)); err != nil {
			return fmt.Errorf("write pairing key: %w", err)
		}
		fmt.Fprintln(stdout, "One-time pairing key saved. Copy it only to the other test device.")
		return nil
	case "offer", "answer":
		return runProbe(parent, command, args[1:], stdout, stderr)
	default:
		usage(stderr)
		return errors.New("unknown command")
	}
}

func usage(out io.Writer) {
	fmt.Fprintln(out, "ogv-p2pcheck keygen -out pair.key")
	fmt.Fprintln(out, "ogv-p2pcheck offer  -key pair.key -out offer.ogvp -in answer.ogvp [options]")
	fmt.Fprintln(out, "ogv-p2pcheck answer -key pair.key -in offer.ogvp -out answer.ogvp [options]")
}

func runProbe(parent context.Context, command string, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	keyFile := flags.String("key", "", "private one-time pairing-key file")
	input := flags.String("in", "", "peer signal file received out of band")
	output := flags.String("out", "", "new local signal file")
	stun := flags.String("stun", "", "optional STUN host:port (no default)")
	turn := flags.String("turn", "", "optional TURN host:port (UDP to TURN)")
	user := flags.String("turn-user", "", "TURN credential username")
	passFile := flags.String("turn-password-file", "", "file with short-lived TURN password")
	relay := flags.Bool("relay-only", false, "require a TURN path for diagnosis")
	loopback := flags.Bool("loopback-only", false, "restrict both endpoint candidates to loopback for fixture tests")
	limit := flags.Duration("timeout", 2*time.Minute, "total diagnostic deadline (maximum 4m)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *keyFile == "" || *input == "" || *output == "" || *input == *output || *limit <= 0 || *limit > 4*time.Minute {
		return errors.New("probe requires -key, distinct -in and -out, and a positive timeout of at most 4m")
	}
	if *relay && *turn == "" {
		return errors.New("-relay-only requires -turn")
	}
	if *turn == "" && (*user != "" || *passFile != "") {
		return errors.New("TURN credentials require -turn")
	}
	if *turn != "" && (*user == "" || *passFile == "") {
		return errors.New("TURN requires -turn-user and -turn-password-file")
	}
	stunURL, err := serverURI("stun", *stun)
	if err != nil {
		return err
	}
	turnURL, err := serverURI("turn", *turn)
	if err != nil {
		return err
	}
	if *loopback && (!loopbackServer(*stun) || !loopbackServer(*turn)) {
		return errors.New("loopback-only requires numeric loopback STUN and TURN addresses")
	}
	keyText, err := readBounded(*keyFile, 256)
	if err != nil {
		return fmt.Errorf("read pairing key: %w", err)
	}
	key, err := nat.ParseProbeKey(keyText)
	if err != nil {
		return err
	}
	options := nat.ProbeOptions{RelayOnly: *relay, LoopbackOnly: *loopback}
	if stunURL != "" {
		options.ICEServers = append(options.ICEServers, webrtc.ICEServer{URLs: []string{stunURL}})
	}
	if turnURL != "" {
		secret, err := readBounded(*passFile, 1024)
		if err != nil {
			return fmt.Errorf("read TURN credential: %w", err)
		}
		secret = strings.TrimSuffix(strings.TrimSuffix(secret, "\n"), "\r")
		if secret == "" || strings.ContainsAny(secret, "\r\n\x00") {
			return errors.New("invalid TURN password file")
		}
		options.ICEServers = append(options.ICEServers, webrtc.ICEServer{URLs: []string{turnURL + "?transport=udp"}, Username: *user, Credential: secret})
	}
	ctx, cancel := context.WithTimeout(parent, *limit)
	defer cancel()
	initiator := command == "offer"
	probe, err := nat.NewPeerProbe(key, initiator, options)
	if err != nil {
		return err
	}
	defer probe.Close()
	if initiator {
		gather, cancelGather := context.WithTimeout(ctx, 15*time.Second)
		token, err := probe.Offer(gather)
		cancelGather()
		if err != nil {
			return err
		}
		if err := writeNew(*output, token); err != nil {
			return fmt.Errorf("write offer: %w", err)
		}
		fmt.Fprintln(stdout, "Offer saved; send it to the peer, then put the peer's answer at -in.")
		answer, err := waitForPeerSignal(ctx, *input)
		if err != nil {
			return err
		}
		if err := probe.ApplyAnswer(answer); err != nil {
			return err
		}
	} else {
		offer, err := waitForPeerSignal(ctx, *input)
		if err != nil {
			return err
		}
		gather, cancelGather := context.WithTimeout(ctx, 15*time.Second)
		token, err := probe.Answer(gather, offer)
		cancelGather()
		if err != nil {
			return err
		}
		if err := writeNew(*output, token); err != nil {
			return fmt.Errorf("write answer: %w", err)
		}
		fmt.Fprintln(stdout, "Answer saved; send it back to the offerer.")
	}
	result, err := probe.Verify(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Verified DTLS: %s %s (ICE %s/%s)\n", result.Route, result.AddressFamily, result.LocalCandidate, result.RemoteCandidate)
	if initiator {
		fmt.Fprintf(stdout, "Application echo RTT: %s (not video latency)\n", result.EchoRTT.Round(time.Microsecond))
	}
	return nil
}

func serverURI(scheme, address string) (string, error) {
	if address == "" {
		return "", nil
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || strings.ContainsAny(host, "/?#@% \t\r\n\\") {
		return "", fmt.Errorf("invalid %s host:port", scheme)
	}
	p := 0
	for _, c := range port {
		if c < '0' || c > '9' {
			return "", fmt.Errorf("invalid %s port", scheme)
		}
		p = p*10 + int(c-'0')
		if p > 65535 {
			return "", fmt.Errorf("invalid %s port", scheme)
		}
	}
	if p == 0 {
		return "", fmt.Errorf("invalid %s port", scheme)
	}
	return scheme + ":" + net.JoinHostPort(host, port), nil
}

func loopbackServer(address string) bool {
	if address == "" {
		return true
	}
	host, _, err := net.SplitHostPort(address)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func readBounded(path string, max int64) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("input is not a regular file")
	}
	if st.Size() > max {
		return "", errors.New("input exceeds size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > max {
		return "", errors.New("input exceeds size limit")
	}
	return string(b), nil
}

func waitForPeerSignal(ctx context.Context, path string) (string, error) {
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	for {
		body, err := readBounded(path, nat.MaxProbeSignalSize+2)
		if err == nil && strings.HasSuffix(body, "\n") && strings.TrimSpace(body) != "" {
			return strings.TrimSpace(body), nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read peer signal: %w", err)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("wait for peer signal: %w", ctx.Err())
		case <-t.C:
		}
	}
}

func writeNew(path, value string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, value+"\n")
	closeErr := f.Close()
	return errors.Join(err, closeErr)
}
