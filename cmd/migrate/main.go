package main

import (
	"context"
	g "github.com/abhinav28birajdar/nexusflow/internal/gateway"
	"github.com/abhinav28birajdar/nexusflow/migrations"
	"log"
	"time"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := g.Database(ctx)
	defer p.Close()
	if e := migrations.Run(ctx, p); e != nil {
		log.Fatal(e)
	}
	log.Print("schema current")
}
