package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// AdoptResult is the outcome of adopting one agent.
type AdoptResult struct {
	Addr  string `json:"addr"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Adopt claims unclaimed agents: a fresh random key is generated per host, installed on the
// agent through /api/enroll (accepted only while the agent has no key), and stored in the
// inventory. Nobody has to create, copy or type a secret.
func Adopt(addrs []string) []AdoptResult {
	var out []AdoptResult
	for _, a := range addrs {
		addr, err := ValidAddr(a)
		r := AdoptResult{Addr: addr}
		if err == nil {
			err = adoptOne(addr)
		}
		if err != nil {
			r.Error = err.Error()
		} else {
			r.OK = true
		}
		out = append(out, r)
	}
	return out
}

func adoptOne(addr string) error {
	hello, err := hello(addr, 4*time.Second)
	if err != nil {
		return fmt.Errorf("no agent answered: %w", err)
	}
	if hello.KeyRequired {
		return fmt.Errorf("already adopted by another manager")
	}
	key := NewKey()
	body, _ := json.Marshal(map[string]string{"key": key})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/api/enroll", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UBAgent", "1")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		m, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("enroll refused: %s", bytes.TrimSpace(m))
	}
	h, err := Upsert(Host{Addr: addr, Key: key, Name: hello.Name})
	if err != nil {
		return err
	}
	_, err = Refresh([]string{h.ID})
	return err
}
