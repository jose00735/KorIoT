package tuya

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"
)

// Found is one device heard on the network.
type Found struct {
	IP         string `json:"ip"`
	ID         string `json:"gwId"`
	ProductKey string `json:"productKey"`
	Version    string `json:"version"`
}

// Discover listens for Tuya broadcasts (UDP 6666, 6667, 7000) for d.
// Devices announce themselves every few seconds; 10 s finds them all.
func Discover(ctx context.Context, d time.Duration) ([]Found, error) {
	return DiscoverWith(ctx, d, nil)
}

// Heard is called for every broadcast received: who sent it, on which
// port, the raw bytes, and what it said (nil when it couldn't be read).
type Heard func(from, local string, data []byte, f *Found)

// DiscoverWith is Discover, reporting every broadcast to heard.
func DiscoverWith(ctx context.Context, d time.Duration, heard Heard) ([]Found, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var mu sync.Mutex
	seen := map[string]Found{}
	var wg sync.WaitGroup
	var firstErr error
	for _, port := range []int{6666, 6667, 7000} {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer pc.Close()
			buf := make([]byte, 2048)
			for {
				pc.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
				n, from, err := pc.ReadFromUDP(buf)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					continue
				}
				payload, err := DecodeBroadcast(buf[:n])
				var f Found
				if err != nil || json.Unmarshal(payload, &f) != nil || f.ID == "" {
					if heard != nil {
						heard(from.String(), pc.LocalAddr().String(), buf[:n], nil)
					}
					continue
				}
				if f.IP == "" {
					f.IP = from.IP.String()
				}
				if heard != nil {
					heard(from.String(), pc.LocalAddr().String(), buf[:n], &f)
				}
				mu.Lock()
				seen[f.ID] = f
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	out := make([]Found, 0, len(seen))
	for _, f := range seen {
		out = append(out, f)
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}
