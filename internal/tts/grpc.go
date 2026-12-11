package tts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	inferencev1 "github.com/luoruofeng/voice-clone-web/gen/inference/v1"
)

// GRPCOptions configures the worker client.
type GRPCOptions struct {
	Addr             string
	ModelVersion     string
	DialTimeout      time.Duration
	RequestTimeout   time.Duration
	FailureThreshold int
	Cooldown         time.Duration
	CAFile           string
	CertFile         string
	KeyFile          string
}

// GRPC is the production client. It keeps one connection, enforces a per-call
// timeout and opens a breaker after consecutive failures so a dead worker turns
// into fast 503s instead of a queue full of timeouts.
type GRPC struct {
	client       inferencev1.InferenceClient
	conn         *grpc.ClientConn
	modelVersion string
	timeout      time.Duration

	mu        sync.Mutex
	failures  int
	openUntil time.Time
	threshold int
	cooldown  time.Duration
}

// NewGRPC dials the worker. Connections are lazy: the worker may still be
// starting when the API boots.
func NewGRPC(opts GRPCOptions) (*GRPC, error) {
	if opts.Addr == "" {
		return nil, errors.New("tts: empty worker address")
	}
	creds, err := transportCredentials(opts)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(opts.Addr,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(4<<20)),
	)
	if err != nil {
		return nil, fmt.Errorf("tts: dial %s: %w", opts.Addr, err)
	}
	threshold := opts.FailureThreshold
	if threshold <= 0 {
		threshold = 3
	}
	cooldown := opts.Cooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	timeout := opts.RequestTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	return &GRPC{
		client: inferencev1.NewInferenceClient(conn), conn: conn,
		modelVersion: opts.ModelVersion, timeout: timeout,
		threshold: threshold, cooldown: cooldown,
	}, nil
}

// Synthesize implements Client.
func (c *GRPC) Synthesize(ctx context.Context, req Request) (Result, error) {
	if err := c.allow(); err != nil {
		return Result{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	resp, err := c.client.Synthesize(callCtx, &inferencev1.SynthesizeRequest{
		VoiceId: req.VoiceID,
		Reference: &inferencev1.AudioRef{
			Path:   req.ReferencePath,
			Sha256: req.ReferenceSHA256,
		},
		Transcript:       req.Transcript,
		Text:             req.Text,
		OutputPath:       req.OutputPath,
		Format:           req.Format,
		SampleRate:       int32(req.SampleRate),
		MaxOutputSeconds: int32(req.MaxOutputSeconds),
		Language:         req.Language,
	})
	if err != nil {
		c.failure()
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return Result{}, ErrTimeout
		}
		if status.Code(err) == codes.DeadlineExceeded {
			return Result{}, ErrTimeout
		}
		if status.Code(err) == codes.FailedPrecondition {
			// The worker refuses audio it cannot decode, that is silent or that
			// has an implausible duration.
			return Result{}, ErrOutputInvalid
		}
		return Result{}, fmt.Errorf("tts: synthesize: %w", err)
	}
	if resp.DurationMs <= 0 {
		c.failure()
		return Result{}, errors.New("tts: worker returned an empty result")
	}
	c.success()
	return Result{DurationMS: int(resp.DurationMs), SampleRate: int(resp.SampleRate)}, nil
}

// Health implements Client.
func (c *GRPC) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := c.client.Health(ctx, &inferencev1.HealthRequest{})
	if err != nil {
		return fmt.Errorf("tts: health: %w", err)
	}
	if !resp.Ready {
		return errors.New("tts: worker is not ready")
	}
	if c.modelVersion != "" && resp.ModelVersion != "" && resp.ModelVersion != c.modelVersion {
		return fmt.Errorf("tts: worker serves %s, want %s", resp.ModelVersion, c.modelVersion)
	}
	return nil
}

// Available implements Client. It never blocks on the network: it only reports
// the state of the breaker, so callers can reject work while the worker is
// known to be down.
func (c *GRPC) Available() error { return c.allow() }

// Close implements Client.
func (c *GRPC) Close() error { return c.conn.Close() }

func (c *GRPC) allow() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.openUntil) {
		return ErrUnavailable
	}
	return nil
}

func (c *GRPC) failure() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures >= c.threshold {
		c.openUntil = time.Now().Add(c.cooldown)
		c.failures = 0
	}
}

func (c *GRPC) success() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
}

func transportCredentials(opts GRPCOptions) (credentials.TransportCredentials, error) {
	if opts.CAFile == "" {
		return insecure.NewCredentials(), nil
	}
	ca, err := os.ReadFile(opts.CAFile)
	if err != nil {
		return nil, fmt.Errorf("tts: read ca: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("tts: ca file contains no certificates")
	}
	cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	if opts.CertFile != "" && opts.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("tts: load client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return credentials.NewTLS(cfg), nil
}
