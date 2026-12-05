// Точка входа сервера. Реализуйте самостоятельно.
//
// Порядок инициализации:
//  1. Загрузить конфигурацию (пакет config)
//  2. Создать хранилище (пакет store)
//  3. Создать сервис (пакет service)
//  4. Запустить воркер начислений в горутине (svc.StartAccrualWorker)
//  5. Создать обработчик и роутер (пакеты handler, router)
//  6. Запустить HTTP-сервер
//  7. Реализовать graceful shutdown по сигналам SIGINT и SIGTERM
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gopherledger/internal/config"
	"gopherledger/internal/handler"
	"gopherledger/internal/middleware"
	"gopherledger/internal/router"
	"gopherledger/internal/service"
	"gopherledger/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Printf("config load: %v", err)
	}

	middleware.SetLogLevel(cfg.LogLevel)

	repo := store.New()
	svc := service.New(repo)
	svc.ConfigureWorker(time.Duration(cfg.AccrualIntervalSeconds)*time.Second, cfg.WorkerConcurrency)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go svc.StartAccrualWorker(ctx)

	h := handler.New(svc)
	httpHandler := router.New(h)

	srv := &http.Server{
		Addr:    cfg.Addr(),
		Handler: httpHandler,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("server listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("shutdown signal: %s", sig)
	case err := <-errCh:
		if err != nil {
			log.Printf("server error: %v", err)
		}
	}

	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
