// Package instance owns the per-profile single-instance endpoint used to hand
// a native shortcut activation to the running GUI client.
package instance

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Owner is the running instance that accepts shortcut activations.
type Owner struct {
	ln       net.Listener
	unlock   func()
	Endpoint string
	token    string
	Requests chan string
	done     chan struct{}
}

type endpointFile struct {
	Address string `json:"address"`
	Token   string `json:"token"`
}

type wireMessage struct {
	Token string `json:"token"`
	ID    string `json:"id,omitempty"`
}

// Acquire becomes the profile's running GUI instance. A nil Owner and nil
// error means another instance already owns the profile.
func Acquire(profile string) (*Owner, error) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, fmt.Errorf("instance: create profile directory: %w", err)
	}

	lockPath := filepath.Join(profile, ".shortcut-instance.lock")
	_, ok, unlock, err := acquireLock(lockPath)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		unlock()
		return nil, fmt.Errorf("instance: listen: %w", err)
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		_ = ln.Close()
		unlock()
		return nil, fmt.Errorf("instance: generate token: %w", err)
	}

	o := &Owner{
		ln:       ln,
		unlock:   unlock,
		Endpoint: filepath.Join(profile, ".shortcut-instance.json"),
		token:    hex.EncodeToString(tokenBytes),
		Requests: make(chan string, 16),
		done:     make(chan struct{}),
	}

	data, err := json.Marshal(endpointFile{Address: ln.Addr().String(), Token: o.token})
	if err != nil {
		_ = ln.Close()
		unlock()
		return nil, err
	}

	if err := writeEndpoint(o.Endpoint, data); err != nil {
		_ = ln.Close()
		unlock()
		return nil, err
	}

	go o.serve()

	return o, nil
}

func (o *Owner) serve() {
	defer close(o.done)

	for {
		conn, err := o.ln.Accept()
		if err != nil {
			return
		}

		go o.handle(conn)
	}
}

func (o *Owner) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	var msg wireMessage
	dec := json.NewDecoder(bufio.NewReader(conn))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&msg); err != nil {
		return
	}

	if subtle.ConstantTimeCompare([]byte(msg.Token), []byte(o.token)) != 1 {
		return
	}

	if msg.ID == "" || len(msg.ID) == 32 {
		select {
		case o.Requests <- msg.ID:
		default:
		}
	}

	_, _ = conn.Write([]byte("ok\n"))
}

// Close stops accepting activations and releases the profile.
func (o *Owner) Close() {
	if o == nil {
		return
	}

	_ = o.ln.Close()
	<-o.done
	_ = os.Remove(o.Endpoint)
	o.unlock()
}

// Forward sends an activation id to the running instance. It retries briefly
// while a newly started owner publishes its endpoint.
func Forward(profile, id string) error {
	endpointPath := filepath.Join(profile, ".shortcut-instance.json")
	deadline := time.Now().Add(3 * time.Second)

	for {
		data, err := os.ReadFile(endpointPath)
		if err == nil {
			var ep endpointFile
			if json.Unmarshal(data, &ep) == nil && ep.Address != "" {
				conn, dialErr := net.DialTimeout("tcp", ep.Address, 500*time.Millisecond)
				if dialErr == nil {
					_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
					err = json.NewEncoder(conn).Encode(wireMessage{Token: ep.Token, ID: id})
					if err == nil {
						var reply string
						_, _ = bufio.NewReader(conn).ReadString('\n')
						_ = reply
					}
					_ = conn.Close()
					if err == nil {
						return nil
					}
				}
			}
		}

		if time.Now().After(deadline) {
			return ErrNotRunning
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// ErrNotRunning means no running instance accepted the activation.
var ErrNotRunning = errors.New("instance: no running client accepted the request")

func writeEndpoint(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".instance-*.tmp")
	if err != nil {
		return fmt.Errorf("instance: create endpoint file: %w", err)
	}

	name := tmp.Name()
	defer os.Remove(name)

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("instance: publish endpoint: %w", err)
	}

	return nil
}
