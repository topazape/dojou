package karukan

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// process is used serially by the common conversion server.
type process struct {
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	output        *bufio.Scanner
	id            uint64
	pendingStatus chan bool
}

func start(binary string) (*process, error) {
	cmd := exec.Command(binary)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	return &process{cmd: cmd, stdin: stdin, output: scanner}, nil
}

// Closing stdin lets karukan-imserver save learning before it exits.
func (p *process) stop() {
	_ = p.stdin.Close()
	timer := time.AfterFunc(5*time.Second, func() { _ = p.cmd.Process.Kill() })
	defer timer.Stop()
	_ = p.cmd.Wait()
}

func (p *process) call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	// A read-only probe may have timed out while the child was busy. Drain
	// its reply before sending another request on this ordered stream.
	if p.pendingStatus != nil {
		select {
		case <-p.pendingStatus:
			p.pendingStatus = nil
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
	p.id++
	request := struct {
		Version string `json:"jsonrpc"`
		ID      uint64 `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", p.id, method, params}
	var reply struct {
		Version string              `json:"jsonrpc"`
		ID      uint64              `json:"id"`
		Result  json.RawMessage     `json:"result"`
		Error   *struct{ Code int } `json:"error"`
	}

	var err error
	if method == "status" {
		// A slow diagnostic must never terminate an active composition.
		if err = json.NewEncoder(p.stdin).Encode(request); err == nil {
			done := make(chan bool, 1)
			go func() { done <- p.output.Scan() }()
			select {
			case ok := <-done:
				if ok {
					err = json.Unmarshal(p.output.Bytes(), &reply)
				}
			case <-ctx.Done():
				p.pendingStatus = done
				return status.FromContextError(ctx.Err()).Err()
			}
		}
	} else {
		// Abandon the entire stream on cancellation of a state-changing operation.
		stop := context.AfterFunc(ctx, func() { _ = p.cmd.Process.Kill() })
		err = json.NewEncoder(p.stdin).Encode(request)
		if err == nil && p.output.Scan() {
			err = json.Unmarshal(p.output.Bytes(), &reply)
		}
		if !stop() || ctx.Err() != nil {
			return status.FromContextError(ctx.Err()).Err()
		}
	}
	if err != nil || reply.ID != p.id || reply.Version != "2.0" {
		return status.Errorf(codes.Unavailable, "invalid karukan-imserver response to %s", method)
	}
	if reply.Error != nil {
		return status.Errorf(codes.Unavailable, "karukan-imserver %s error %d", method, reply.Error.Code)
	}
	if len(reply.Result) == 0 || reply.Result[0] != '{' || json.Unmarshal(reply.Result, result) != nil {
		return status.Errorf(codes.Unavailable, "invalid karukan-imserver %s result", method)
	}
	return nil
}

// brew services may run with a PATH that omits the Apple Silicon Homebrew bin directory.
func binaryPath() (string, error) {
	path, err := exec.LookPath("karukan-imserver")
	if err == nil {
		return path, nil
	}
	const brewPath = "/opt/homebrew/bin/karukan-imserver"
	if path, err = exec.LookPath(brewPath); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("karukan-imserver is required when engine is karukan: %w", os.ErrNotExist)
}
