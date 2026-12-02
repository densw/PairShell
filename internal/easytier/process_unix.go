//go:build !windows

package easytier

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
)

type coreProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func (p *coreProcess) Done() <-chan struct{} { return p.done }
func (p *coreProcess) Close() error {
	var err error
	p.once.Do(func() { err = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); <-p.done })
	return err
}

// Fixed script, with all paths/arguments passed positionally. The guardian lives
// independently of the app, watches the original owner PID, and caps Core at 2h.
// This is a best-effort Unix guard; rapid PID reuse can delay owner-death detection.
const coreGuardian = `owner=$1; config=$2; work=$3; shift 3
"$@" & child=$!
(
 n=0
 while kill -0 "$owner" 2>/dev/null && [ "$n" -lt 7200 ]; do sleep 1; n=$((n+1)); done
 kill -TERM "$child" 2>/dev/null
 sleep 2
 kill -KILL "$child" 2>/dev/null
) & watcher=$!
trap 'kill -TERM "$child" "$watcher" 2>/dev/null' HUP INT TERM
wait "$child"
result=$?
kill -TERM "$watcher" 2>/dev/null
wait "$watcher" 2>/dev/null
rm -f -- "$config"
rmdir -- "$work" 2>/dev/null
exit "$result"`

func startCore(core, config, work string) (managedProcess, error) {
	rpc, err := reservePort()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/bin/sh", "-c", coreGuardian, "pairshell-easytier-guard", strconv.Itoa(os.Getpid()), config, work, core, "-c", config, "-r", "127.0.0.1:"+strconv.Itoa(rpc), "--rpc-portal-whitelist", "::1/128", "--disable-env-parsing")
	cmd.Dir = work
	cmd.Env = cleanEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &coreProcess{cmd: cmd, done: make(chan struct{})}
	go func() { cmd.Wait(); close(p.done) }()
	return p, nil
}
