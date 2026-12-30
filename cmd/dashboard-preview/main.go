// Command dashboard-preview shows the dashboard in every state it can have, with invented
// data. It is a tool for working on the page and is not released.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"getspin/internal/dashboard"
)

func main() {
	port := flag.Int("port", 7750, "port on localhost")
	dir := flag.String("page", "internal/dashboard/page", "directory with the files of the page")
	flag.Parse()
	if _, err := os.Stat(*dir); err != nil {
		fmt.Fprintln(os.Stderr, "Error: run this from the root of the repository, or set -page:", err)
		os.Exit(1)
	}
	address := fmt.Sprintf("127.0.0.1:%d", *port)
	fmt.Printf("Dashboard preview: http://%s\nPress Ctrl+C to stop it.\n", address)
	server := &http.Server{Addr: address, Handler: dashboard.Preview(*dir), ReadHeaderTimeout: 5 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
