package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"atoms-full/internal/api"
	"atoms-full/internal/graph"
	"atoms-full/internal/llm"
	"atoms-full/internal/store"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	ctx := context.Background()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("缺少 DATABASE_URL")
	}
	st, err := store.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("初始化数据库失败: %v", err)
	}

	client := &llm.Client{
		GatewayURL: os.Getenv("MODEL_GATEWAY_URL"),
		BaseURL:    os.Getenv("MODEL_BASE_URL"),
		APIKey:     os.Getenv("MODEL_API_KEY"),
		Model:      os.Getenv("MODEL_NAME"),
	}
	if client.GatewayURL == "" && (client.BaseURL == "" || client.APIKey == "") {
		log.Printf("警告：未配置模型网关或 Ark key，生成接口会失败")
	}
	g, err := graph.New(ctx, st, client)
	if err != nil {
		log.Fatalf("初始化 Eino 图失败: %v", err)
	}
	pg, err := graph.NewPatch(ctx, st, client)
	if err != nil {
		log.Fatalf("初始化增量修改图失败: %v", err)
	}
	if client.CanPatch() {
		log.Printf("增量修改模式：直连模型（%s），模型只输出补丁块", client.ModelName())
	} else {
		log.Printf("增量修改模式：无直连模型，回退为整体重写 + diff 确认")
	}

	srv := api.New(st, g, pg, client, env("WEB_ROOT", "./web/out"), os.Getenv("PUBLIC_BASE_URL"))
	port := env("PORT", "80")
	httpServer := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("atoms-full listening on :%s, web=%s", port, env("WEB_ROOT", "./web/out"))
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP 服务退出: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}
