package main

import (
	"context"
	"fmt"
	g "github.com/abhinav28birajdar/nexusflow/internal/gateway"
	"golang.org/x/term"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "bootstrap":
			if len(os.Args) != 3 {
				log.Fatal("bootstrap NAME")
			}
			var b []byte
			var e error
			if term.IsTerminal(int(os.Stdin.Fd())) {
				fmt.Print("New password (12-256 characters): ")
				b, e = term.ReadPassword(int(os.Stdin.Fd()))
			} else {
				b, e = io.ReadAll(io.LimitReader(os.Stdin, 258))
			}
			if e != nil {
				log.Fatal("password input failed")
			}
			p := g.Database(ctx)
			defer p.Close()
			if e = g.Bootstrap(ctx, p, os.Args[2], strings.TrimRight(string(b), "\r\n")); e != nil {
				log.Fatal(e)
			}
			fmt.Println("Administrator created")
			return
		case "check":
			c := http.Client{Timeout: 2 * time.Second}
			res, e := c.Get("http://127.0.0.1:8082/ready")
			if e != nil || res.StatusCode != 200 {
				os.Exit(1)
			}
			res.Body.Close()
			return
		default:
			log.Fatal("unknown command")
		}
	}
	stop := g.Tracing(ctx, "gateway")
	defer stop()
	if e := g.Run(ctx); e != nil {
		log.Fatal(e)
	}
}
