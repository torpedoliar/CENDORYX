package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

type signalReply struct {
	Cursor  string
	Reasons []string
	Hold    int `json:"hold_seconds"`
}

func exerciseFleet(ctx context.Context, base, admin, cookie string, fanout int, spread time.Duration, fleet []labAgent) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute+spread)
	defer cancel()
	dashboard := &http.Client{Transport: &http.Transport{}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer dashboard.CloseIdleConnections()
	wanted := map[string]bool{}
	for _, a := range fleet {
		if !ids.IsUUID(a.id) || wanted[a.id] {
			return errors.New("missing or duplicate enrolled device ID")
		}
		wanted[a.id] = true
		defer a.client.CloseIdleConnections()
	}
	start := time.Now()
	for cursor, pages := "", 0; ; pages++ {
		if pages > 1000 {
			return errors.New("pagination did not terminate")
		}
		var page struct {
			Devices []struct{ ID string }
			Next    string `json:"next_page_token"`
		}
		if err := request(ctx, dashboard, admin, "/v1/devices?page_size=100&page_token="+url.QueryEscape(cursor), "", cookie, "", nil, &page, 200); err != nil {
			return err
		}
		for _, d := range page.Devices {
			delete(wanted, d.ID)
		}
		if page.Next == "" {
			break
		}
		if page.Next == cursor {
			return errors.New("pagination cursor repeated")
		}
		cursor = page.Next
	}
	if len(wanted) > 0 {
		return fmt.Errorf("inventory missing %d simulated devices", len(wanted))
	}
	fmt.Printf("inventory_devices=%d duration=%s\n", len(fleet), time.Since(start))
	var wg sync.WaitGroup
	peakReady := make(chan struct{}, len(fleet))
	errs := make(chan error, 1)
	heartbeat := make([]time.Duration, len(fleet))
	delivery := make([]time.Duration, fanout)
	dispatch := make([]time.Time, fanout)
	command := make([]chan string, fanout)
	for i := range command {
		command[i] = make(chan string, 1)
	}
	fail := func(err error) {
		select {
		case errs <- err:
		default:
		}
		cancel()
	}
	cpuStart, cpuOK := cgroupCPU()
	phaseStart := time.Now()
	for i, a := range fleet {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-time.After(heartbeatOffset(i, len(fleet), spread)):
			case <-ctx.Done():
				return
			}
			t := time.Now()
			if err := post(ctx, a.client, base, "/v1/agent/heartbeat", "", struct{}{}, nil, 200); err != nil {
				fail(err)
				return
			}
			heartbeat[i] = time.Since(t)
			peakReady <- struct{}{}
			for {
				var sig signalReply
				if err := post(ctx, a.client, base, "/v1/agent/signal", "", map[string]any{"cursor": a.cursor, "hold_seconds": 30}, &sig, 200); err != nil {
					fail(err)
					return
				}
				if i >= fanout {
					if sig.Hold != 30 {
						fail(errors.New("expected an authenticated long-poll"))
					}
					return
				}
				a.cursor = sig.Cursor
				if !slices.Contains(sig.Reasons, "new_commands") {
					continue
				}
				observed := time.Now()
				var claimed struct{ Commands []struct{ ID, Type string } }
				if err := request(ctx, a.client, base, "/v1/agent/commands", "", "", "", nil, &claimed, 200); err != nil {
					fail(err)
					return
				}
				var expected string
				select {
				case expected = <-command[i]:
				case <-ctx.Done():
					return
				}
				for _, c := range claimed.Commands {
					if c.ID != expected || c.Type != "ring" {
						continue
					}
					delivery[i] = observed.Sub(dispatch[i])
					if err := post(ctx, a.client, base, "/v1/agent/commands/"+c.ID+"/ack", "", map[string]string{"result": "succeeded"}, nil, 200); err != nil {
						fail(err)
					}
					return
				}
				fail(errors.New("expected ring command was not claimed"))
				return
			}
		}()
	}
	ready := 0
	for ready < len(fleet) {
		select {
		case <-peakReady:
			ready++
		case <-ctx.Done():
			goto wait
		}
	}
	fmt.Printf("fleet_heartbeat_samples=%d fleet_heartbeat_p95=%s spread=%s\n", len(fleet), p95(heartbeat), spread)
	if cpuEnd, ok := cgroupCPU(); ok && cpuOK {
		elapsed := time.Since(phaseStart)
		fmt.Printf("heartbeat_phase_cpu_cores=%.2f elapsed=%s\n", float64(cpuEnd-cpuStart)/float64(elapsed.Microseconds()), elapsed)
	}
	for i := 0; i < fanout && ctx.Err() == nil; i++ {
		var out struct{ ID string }
		dispatch[i] = time.Now()
		a := fleet[i]
		if err := request(ctx, dashboard, admin, "/v1/devices/"+a.id+"/commands", "", cookie, "load-ring-"+a.id, map[string]string{"type": "ring"}, &out, 201); err != nil {
			fail(err)
			break
		}
		if !ids.IsUUID(out.ID) {
			fail(errors.New("dispatch returned invalid command ID"))
			break
		}
		command[i] <- out.ID
	}
wait:
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	fmt.Printf("fleet_completed=%d ack_count=%d command_p95=%s\n", len(fleet), fanout, p95(delivery))
	return nil
}
