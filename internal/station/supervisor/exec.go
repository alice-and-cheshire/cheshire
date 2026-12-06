// exec.go: a real process. It gets its own process group: the wrapper (start-audiod on the Mini)
// may not exec, and a signal to the sh alone would leave audiod alive; the signal goes to the whole
// group.
package supervisor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// ExecStarter starts bin with args; output goes to the end of logPath ("" means cheshired's stderr).
func ExecStarter(bin string, args []string, logPath string) Starter {
	return func() (Process, error) {
		if _, err := os.Stat(bin); err != nil {
			return nil, fmt.Errorf("no %s: %w", bin, err)
		}
		cmd := exec.Command(bin, args...)
		var logf *os.File
		if logPath != "" {
			f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				return nil, err
			}
			logf = f
			cmd.Stdout, cmd.Stderr = f, f
		} else {
			cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		}
		cmd.SysProcAttr = sysProcAttr()
		if err := cmd.Start(); err != nil {
			if logf != nil {
				_ = logf.Close()
			}
			return nil, err
		}
		return &execProcess{cmd: cmd, log: logf}, nil
	}
}

type execProcess struct {
	cmd *exec.Cmd
	log *os.File
}

func (p *execProcess) Pid() int { return p.cmd.Process.Pid }

func (p *execProcess) Wait() int {
	err := p.cmd.Wait()
	if p.log != nil {
		_ = p.log.Close()
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return -1
	}
	st, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if ok && st.Signaled() {
		return 128 + int(st.Signal())
	}
	return p.cmd.ProcessState.ExitCode()
}

// Signal goes to the whole process group.
func (p *execProcess) Signal(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return p.cmd.Process.Signal(sig)
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, s); err != nil {
		return p.cmd.Process.Signal(sig)
	}
	return nil
}
