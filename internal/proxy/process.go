package proxy

import (
	"io"
	"os/exec"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
)

// exitGrace is how long a server may take to exit before it is killed.
const exitGrace = 2 * time.Second

// process is a running language server.
type process struct {
	cmd    *exec.Cmd
	out    *jsonrpc.Writer
	exited chan struct{}
}

// startProcess runs a language server. onMessage is called for each message
// and onExit once after the last one, both from the same goroutine.
func startProcess(command []string, stderr io.Writer, onMessage func(*jsonrpc.Message), onExit func(error)) (*process, error) {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, out: jsonrpc.NewWriter(stdin), exited: make(chan struct{})}
	go func() {
		r := jsonrpc.NewReader(stdout)
		var readErr error
		for {
			m, err := r.Read()
			if err != nil {
				if err != io.EOF {
					readErr = err
				}
				break
			}
			onMessage(m)
		}
		if readErr != nil {
			cmd.Process.Kill() // it no longer speaks the protocol
		}
		p.out.Close()
		err := cmd.Wait()
		if readErr != nil {
			err = readErr
		}
		close(p.exited)
		onExit(err)
	}()
	return p, nil
}

func (p *process) send(m *jsonrpc.Message) { p.out.Send(m) }

// stop closes the server's input and kills it if it does not exit in time.
func (p *process) stop(grace time.Duration) {
	p.out.Close()
	select {
	case <-p.exited:
	case <-time.After(grace):
		p.cmd.Process.Kill()
		<-p.exited
	}
}
