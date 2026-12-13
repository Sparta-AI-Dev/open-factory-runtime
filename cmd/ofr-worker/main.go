// AgentCore image entry point. Do not expose it as a public HTTP service.
package main

import (
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	tool := os.Getenv("OFR_WORKER_AGENT")
	if tool == "" {
		tool = "mock"
	}
	s := http.Server{Addr: ":8080", Handler: runtime.WorkerHandler(tool), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second}
	log.Fatal(s.ListenAndServe())
}
