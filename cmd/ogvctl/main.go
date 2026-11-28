// ogvctl 是 OpenGV 服务通道的命令行客户端：ls / get / put / tunnel。
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"opengv/internal/proto"
	"opengv/internal/svc"
)

func usage() {
	fmt.Fprintf(os.Stderr, "usage: ogvctl [--host H] [--port P] [--password PW] <ls|get|put|tunnel> ...\n")
	flag.PrintDefaults()
	os.Exit(2)
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func main() {
	host := flag.String("host", "127.0.0.1", "host address")
	port := flag.Int("port", proto.PortCtrl, "control/service port")
	password := flag.String("password", "", "service password")
	flag.Usage = usage
	flag.Parse()
	if flag.NArg() < 1 {
		usage()
	}
	addr := fmt.Sprintf("%s:%d", *host, *port)
	cmd := flag.Arg(0)
	args := flag.Args()[1:]

	if cmd == "tunnel" {
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "tunnel <localPort> <targetHost> <targetPort>")
			os.Exit(2)
		}
		target := fmt.Sprintf("%s:%s", args[1], args[2])
		if err := svc.Tunnel(addr, *password, "127.0.0.1:"+args[0], target); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cl, err := svc.Dial(addr, *password)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer cl.Close()

	switch cmd {
	case "ls":
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "ls <path>")
			os.Exit(2)
		}
		entries, err := cl.List(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, e := range entries {
			kind := "-"
			if e.IsDir {
				kind = "d"
			}
			ts := time.Unix(0, int64(e.Mtime-116444736000000000)*100).Format("2006-01-02 15:04")
			fmt.Printf("%s %10s %s  %s\n", kind, human(int64(e.Size)), ts, e.Name)
		}
		fmt.Printf("%d entries\n", len(entries))
	case "get":
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "get <remote> [local]")
			os.Exit(2)
		}
		local := ""
		if len(args) > 1 {
			local = args[1]
		}
		n, err := cl.Get(args[0], local)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("get %s -> %s (%s)\n", args[0], human(n), human(n))
	case "put":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "put <local> <remote>")
			os.Exit(2)
		}
		n, err := cl.Put(args[0], args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("put %s -> %s (%s)\n", args[0], args[1], human(n))
	case "mkdir":
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "mkdir <remote-dir>")
			os.Exit(2)
		}
		if err := cl.Mkdir(args[0]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("mkdir %s\n", args[0])
	case "del":
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "del <remote-path>")
			os.Exit(2)
		}
		if err := cl.Delete(args[0]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("del %s\n", args[0])
	case "rename":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "rename <from> <to>")
			os.Exit(2)
		}
		if err := cl.Rename(args[0], args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("rename %s -> %s\n", args[0], args[1])
	default:
		usage()
	}
}
