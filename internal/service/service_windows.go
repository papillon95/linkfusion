//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func connect() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, ErrNeedAdmin
	}
	return m, err
}

// Install creates the service, set to start automatically and restart on
// failure, and starts it. An existing one is replaced.
func Install(s Spec) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if old, err := m.OpenService(WinName); err == nil {
		stop(old)
		old.Delete()
		old.Close()
		time.Sleep(time.Second) // let the SCM finish deleting
	}
	h, err := m.CreateService(WinName, s.Exe, mgr.Config{
		DisplayName:      DisplayName,
		Description:      "Spreads network connections across several network interfaces.",
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: false,
	}, s.Args...)
	if err != nil {
		return err
	}
	defer h.Close()
	h.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 3600)
	return h.Start()
}

func stop(h *mgr.Service) {
	st, err := h.Control(svc.Stop)
	if err != nil {
		return
	}
	for i := 0; i < 40 && st.State != svc.Stopped; i++ {
		time.Sleep(250 * time.Millisecond)
		if st, err = h.Query(); err != nil {
			return
		}
	}
}

// Uninstall stops and deletes the service.
func Uninstall() error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	h, err := m.OpenService(WinName)
	if err != nil {
		return fmt.Errorf("not installed")
	}
	defer h.Close()
	stop(h)
	return h.Delete()
}

// Query reports whether the service is installed and running.
func Query() (Status, error) {
	var st Status
	m, err := connect()
	if err != nil {
		return st, err
	}
	defer m.Disconnect()
	h, err := m.OpenService(WinName)
	if err != nil {
		return st, nil
	}
	defer h.Close()
	st.Installed = true
	q, err := h.Query()
	if err != nil {
		return st, err
	}
	st.Running = q.State == svc.Running
	st.Detail = fmt.Sprintf("state %d, pid %d", q.State, q.ProcessId)
	return st, nil
}

// RunIfService runs run under the service control manager when the
// process was started as a service, and returns true; otherwise false.
func RunIfService(run Runner) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, err
	}
	return true, svc.Run(WinName, handler{run})
}

type handler struct{ run Runner }

func (h handler) Execute(args []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			cancel()
			if err != nil {
				return true, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
				}
				return false, 0
			}
		}
	}
}
