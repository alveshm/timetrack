// Comando healthcheck faz um GET e sai com 0 se a resposta for 2xx.
//
// As imagens de produção são distroless e não têm wget nem curl; este binário
// vai junto para o HEALTHCHECK do Docker e para o docker compose de produção.
//
//	healthcheck http://127.0.0.1:8080/healthz
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func main() {
	url := "http://127.0.0.1:8080/healthz"
	if len(os.Args) > 1 {
		url = os.Args[1]
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		os.Exit(1)
	}
	_ = res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		fmt.Fprintln(os.Stderr, "healthcheck: status", res.StatusCode)
		os.Exit(1)
	}
}
