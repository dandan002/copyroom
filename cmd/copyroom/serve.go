package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/emersion/go-smtp"

	"github.com/dandan002/copyroom/internal/api"
	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dashboard"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/inbound"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
	"github.com/dandan002/copyroom/internal/webhook"
)

func serve(ctx context.Context, cfg config.Config, st *store.Store, box *secret.Box, sending *relay.Source) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	sender := outbound.New(cfg.Hostname, outbound.Direct{Self: cfg.SMTPAddr}, sending.Get, st, log)
	hooks := webhook.New(cfg, st, box, log)
	a := api.New(cfg, sending.Get, st, box, sender.Wake, log)
	in, err := inbound.New(cfg, st, net.DefaultResolver, log)
	if err != nil {
		return err
	}
	org, err := st.Org(ctx, "default")
	if err != nil {
		return err
	}
	resolver := &dns.Net{}
	handler := a.Handler()
	if cfg.Dashboard {
		handler = dashboard.New(cfg, org, sending, st, box, a, resolver, sender, log).Handler(handler)
	}
	web := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	webListener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	smtpListener, err := net.Listen("tcp", cfg.SMTPAddr)
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	wg.Go(func() { a.Run(ctx, hooks.Wake) })
	wg.Go(func() { hooks.Run(ctx) })
	wg.Go(func() { verifyDomains(ctx, cfg, sending, resolver, st, log) })
	wg.Go(func() { watchDirect(ctx, sending, sender, resolver, st, log) })
	if cfg.KeepFor > 0 {
		wg.Go(func() { forget(ctx, cfg.KeepFor, st, log) })
	}
	wg.Go(func() { sending.Run(ctx, log) })
	wg.Go(func() { sender.Run(ctx) })
	if !sending.Get().Enabled() {
		log.Warn("sending is off, so agents can receive mail but not send it")
	}
	failed := make(chan error, 2)
	go func() {
		if err := web.Serve(webListener); !errors.Is(err, http.ErrServerClosed) {
			failed <- fmt.Errorf("http: %w", err)
		}
	}()
	go func() {
		if err := in.Serve(inbound.Limit(smtpListener)); err != nil && !errors.Is(err, smtp.ErrServerClosed) {
			failed <- fmt.Errorf("smtp: %w", err)
		}
	}()
	log.Info("CopyRoom is running", "http", cfg.HTTPAddr, "smtp", cfg.SMTPAddr, "url", cfg.BaseURL)

	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stop()
	log.Info("stopping")
	grace, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	web.Shutdown(grace)
	in.Shutdown(grace)
	in.Close()
	wg.Wait()
	return err
}

// forget deletes mail once it's old enough, every hour.
func forget(ctx context.Context, keep time.Duration, st *store.Store, log *slog.Logger) {
	for {
		total := int64(0)
		for {
			n, err := st.Forget(ctx, time.Now().Add(-keep))
			if err != nil && ctx.Err() == nil {
				log.Error("deleting old mail", "err", err)
			}
			if total += n; err != nil || n == 0 {
				break
			}
		}
		if total > 0 {
			log.Info("deleted old mail", "emails", total)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// watchDirect looks soon after starting, and then every half hour, at whether this server can deliver mail itself while
// that's how mail goes out, so that whoever runs it hears when it can't.
func watchDirect(ctx context.Context, sending *relay.Source, sender *outbound.Sender, resolver *dns.Net, st *store.Store, log *slog.Logger) {
	wait := 15 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 30 * time.Minute
		if !sending.Get().Direct {
			continue
		}
		steps := ops.TryDirect(ctx, sender, resolver)
		if ctx.Err() != nil {
			return
		}
		if err := ops.SaveDirect(ctx, st, steps); err != nil {
			log.Error("saving whether this server can deliver mail itself", "err", err)
		}
		if p, ok := (ops.Direct{Steps: steps}).Problem(); ok && p.StopsMail() {
			log.Warn("this server can't deliver mail itself", "check", p.Title)
		} else if ok {
			log.Warn("some mail from this server may be refused", "check", p.Title)
		}
	}
}

// verifyDomains keeps looking for the DNS records of domains that aren't verified yet, and now and then at the others'.
func verifyDomains(ctx context.Context, cfg config.Config, sending *relay.Source, resolver *dns.Net, st *store.Store, log *slog.Logger) {
	for {
		ds, err := st.UnverifiedDomains(ctx)
		if err != nil && ctx.Err() == nil {
			log.Error("reading unverified domains", "err", err)
		}
		for _, d := range ds {
			if _, ok := dns.CheckAll(ctx, resolver, d, cfg.Hostname, sending.Get()); !ok {
				continue
			}
			if err := st.MarkVerified(ctx, d.ID); err != nil {
				log.Warn("can't verify a domain", "domain", d.Name, "err", err)
				continue
			}
			log.Info("verified a domain", "domain", d.Name)
		}
		// The sandbox has no use for DNS.
		if !cfg.Sandbox {
			ds, err := st.DomainsToRecheck(ctx)
			if err != nil && ctx.Err() == nil {
				log.Error("reading domains to check again", "err", err)
			}
			for _, d := range ds {
				checks, _ := dns.CheckAll(ctx, resolver, d, cfg.Hostname, sending.Get())
				wrong, known := dns.Wrong(checks)
				if !known {
					continue
				}
				if wrong > d.RecordsWrong {
					log.Warn("a domain's DNS records aren't right any more", "domain", d.Name, "wrong", wrong)
				}
				if err := st.SetRecordsWrong(ctx, d.ID, wrong); err != nil && ctx.Err() == nil {
					log.Error("saving what a domain's records are like", "err", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
	}
}
