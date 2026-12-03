package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

type tailnetRoute struct {
	configuration.Tailscale
	RelaySHA256 string `json:"relaySHA256"`
}

const phoneRelayPID = remoteBackupDir + "/tailscale-relay.pid"
const phoneRelayLog = remoteBackupDir + "/tailscale-relay.log"

func (p tailnetRoute) validate() error {
	if err := p.Tailscale.Validate(); err != nil {
		return err
	}
	if !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(p.RelaySHA256) {
		return fmt.Errorf("invalid phone relay receipt")
	}
	return nil
}
func (p tailnetRoute) executable() string { return remoteBackupDir + "/phone-relay-" + p.RelaySHA256 }
func (p tailnetRoute) arguments() []string {
	return []string{p.executable(), "--target", p.ServerIP + ":443", "--phone-ip", p.PhoneIP}
}

func relayCommandMatches(data []byte, expected []string) bool {
	args := bytes.Split(bytes.TrimSuffix(data, []byte{0}), []byte{0})
	if len(args) != len(expected) {
		return false
	}
	for i, value := range expected {
		if string(args[i]) != value {
			return false
		}
	}
	return true
}

func (r *NativeRunner) savedPhoneRelay() (tailnetRoute, error) {
	var plan tailnetRoute
	data, err := os.ReadFile(r.tailnetReceipt())
	if err != nil {
		return plan, err
	}
	err = json.Unmarshal(data, &plan)
	return plan, err
}

func (r *NativeRunner) phoneRelayProcess(ctx context.Context, serial string, plan tailnetRoute) (int, error) {
	text, err := r.shell(ctx, serial, "if [ -f "+shellQuote(phoneRelayPID)+" ]; then cat "+shellQuote(phoneRelayPID)+"; fi")
	if err != nil {
		return 0, err
	}
	if text == "" {
		return 0, nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || pid <= 1 {
		return 0, fmt.Errorf("invalid saved phone relay PID")
	}
	directory := "/proc/" + strconv.Itoa(pid)
	if _, err := r.shell(ctx, serial, "test -d "+directory); err != nil {
		return 0, nil
	}
	command, err := r.readRootFile(ctx, serial, directory+"/cmdline")
	if err != nil {
		return 0, err
	}
	if len(command) == 0 {
		return 0, nil
	} // exited, awaiting reaping
	if !relayCommandMatches(command, plan.arguments()) {
		return 0, fmt.Errorf("phone relay PID belongs to another process; refusing to replace it")
	}
	return pid, nil
}

func (r *NativeRunner) stopPhoneRelay(ctx context.Context, serial string) error {
	plan, err := r.savedPhoneRelay()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if plan.RelaySHA256 == "" {
		return nil
	} // original direct-IP receipt, no process
	if err := plan.validate(); err != nil {
		return err
	}
	identity, err := r.adb(ctx, serial, "shell", "getprop", "ro.serialno")
	if err != nil {
		return err
	}
	if identity != plan.DeviceSerial {
		return fmt.Errorf("phone relay receipt belongs to another Android device")
	}
	pid, err := r.phoneRelayProcess(ctx, serial, plan)
	if err != nil {
		return err
	}
	if pid != 0 {
		if _, err := r.shell(ctx, serial, "kill "+strconv.Itoa(pid)); err != nil {
			return err
		}
		for i := 0; i < 15; i++ {
			current, err := r.phoneRelayProcess(ctx, serial, plan)
			if err != nil {
				return err
			}
			if current == 0 {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			if i == 14 {
				return fmt.Errorf("phone relay did not stop")
			}
		}
	}
	_, err = r.shell(ctx, serial, "rm -f "+shellQuote(phoneRelayPID))
	return err
}

func (r *NativeRunner) startPhoneRelay(ctx context.Context, serial string, settings configuration.Tailscale) error {
	source := filepath.Join(r.cfg.ProgramDir(), "bin", "ptcgp-phone-relay")
	hash, err := fileSHA256(source)
	if err != nil {
		return fmt.Errorf("bundled phone relay unavailable: %w", err)
	}
	plan := tailnetRoute{Tailscale: settings, RelaySHA256: hash}
	if err := plan.validate(); err != nil {
		return err
	}
	previous, err := r.savedPhoneRelay()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && previous.RelaySHA256 != "" && previous != plan {
		if err := r.stopPhoneRelay(ctx, serial); err != nil {
			return err
		}
	}
	pid, err := r.phoneRelayProcess(ctx, serial, plan)
	if err != nil {
		return err
	}
	if pid == 0 {
		if _, err := r.shell(ctx, serial, "mkdir -p "+shellQuote(remoteBackupDir)); err != nil {
			return err
		}
		if err := r.checkHash(ctx, serial, plan.executable(), hash); err != nil {
			if err := r.pushRootFile(ctx, serial, source, plan.executable(), "755"); err != nil {
				return err
			}
			if err := r.checkHash(ctx, serial, plan.executable(), hash); err != nil {
				return err
			}
		}
	}
	// Record exact executable hash/arguments before starting a root-owned helper.
	if err := provision.WriteJSON(r.tailnetReceipt(), plan); err != nil {
		return err
	}
	if pid != 0 {
		return nil
	}
	args := plan.arguments()
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	command := "nohup " + strings.Join(quoted, " ") + " </dev/null >" + shellQuote(phoneRelayLog) + " 2>&1 & echo $! >" + shellQuote(phoneRelayPID)
	if _, err := r.shell(ctx, serial, command); err != nil {
		return err
	}
	for i := 0; i < 10; i++ {
		if pid, err := r.phoneRelayProcess(ctx, serial, plan); err != nil {
			return err
		} else if pid != 0 {
			// The process must have bound loopback before the game is opened.
			if _, err := r.shell(ctx, serial, "test -s "+shellQuote(phoneRelayLog)+" && grep -q 'relay ready' "+shellQuote(phoneRelayLog)); err == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	log, _ := r.shell(ctx, serial, "tail -n 3 "+shellQuote(phoneRelayLog))
	return fmt.Errorf("phone relay could not start: %s", log)
}
