// anim3 API server (Go)
// ----------------------
// Envuelve la librería github.com/dst3v3n/api-anime (AnimeFLV, en español)
// en una API HTTP simple para que la app PHP (InfinityFree) la consuma.
//
// Deploy: Render (free tier), sin necesidad de Playwright/Chromium para
// los endpoints básicos (search, info, links). El extractor de URL directa
// (ExtractURL) requiere Chrome y NO se usa en este server por simplicidad:
// devolvemos las URLs de embed tal cual (Mega, StreamTape, StreamWish, etc)
// para reproducir vía iframe, que es como veníamos armando anim3.
//
// Build:  go build -o anim3-api .
// Start:  ./anim3-api
// Render inyecta la variable de entorno PORT automáticamente.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	apianime "github.com/dst3v3n/api-anime"
	"github.com/dst3v3n/api-anime/config"
)

var service *apianime.AnimeFlv

type apiError struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("error escribiendo respuesta JSON: %v", err)
	}
}

func withTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Second)
}

// GET /health
func handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "ok",
		"service": "anim3-api (Go / api-anime / AnimeFLV)",
	})
}

// GET /search?q=naruto&page=1
func handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"Falta el parámetro 'q'"})
		return
	}
	page := parsePage(r.URL.Query().Get("page"))

	ctx, cancel := withTimeout()
	defer cancel()

	result, err := service.SearchAnime(ctx, query, page)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, apiError{"Error buscando en AnimeFLV: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"data":     result,
	})
}

// GET /anime/{id}  (idAnime va como query param ?id=one-piece-tv para evitar
// líos con slugs que contengan barras; ver nota de ruteo abajo)
func handleAnimeInfo(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"Falta el parámetro 'id'"})
		return
	}

	ctx, cancel := withTimeout()
	defer cancel()

	info, err := service.AnimeInfo(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiError{"No se encontró info para '" + id + "': " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"id":       id,
		"data":     info,
	})
}

// GET /links?id=one-piece-tv&episode=1150
func handleLinks(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	episodeStr := r.URL.Query().Get("episode")
	if id == "" || episodeStr == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"Faltan parámetros 'id' y/o 'episode'"})
		return
	}
	episode, err := strconv.ParseUint(episodeStr, 10, 32)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{"'episode' debe ser un número"})
		return
	}

	ctx, cancel := withTimeout()
	defer cancel()

	links, err := service.Links(ctx, id, uint(episode))
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiError{
			"No se encontraron enlaces para '" + id + "' ep " + episodeStr + ": " + err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"id":       id,
		"episode":  episode,
		"data":     links,
	})
}

// GET /recent/animes
func handleRecentAnime(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout()
	defer cancel()

	result, err := service.RecentAnime(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, apiError{"Error obteniendo animes recientes: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"data":     result,
	})
}

// GET /recent/episodes
func handleRecentEpisode(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout()
	defer cancel()

	result, err := service.RecentEpisode(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, apiError{"Error obteniendo episodios recientes: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"data":     result,
	})
}

func parsePage(raw string) uint {
	if raw == "" {
		return 1
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n == 0 {
		return 1
	}
	return uint(n)
}

// corsMiddleware permite requests desde cualquier origen (el PHP en
// InfinityFree consume esto server-side, pero lo dejamos abierto por si
// en algún momento se llama desde el navegador).
func corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next(w, r)
	}
}

func main() {
	// Deshabilitamos el caché Redis/Valkey explícitamente: Render (plan free)
	// no tiene un Redis corriendo, y NewAnimeFlv() hace panic si no puede
	// conectar salvo que le digamos explícitamente que no lo use.
	cfg := config.NewConfigWithDefaults().WithEnableCache(false)
	config.InitConfig(cfg)

	service = apianime.NewAnimeFlv()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", corsMiddleware(handleHealth))
	mux.HandleFunc("/search", corsMiddleware(handleSearch))
	mux.HandleFunc("/anime", corsMiddleware(handleAnimeInfo))
	mux.HandleFunc("/links", corsMiddleware(handleLinks))
	mux.HandleFunc("/recent/animes", corsMiddleware(handleRecentAnime))
	mux.HandleFunc("/recent/episodes", corsMiddleware(handleRecentEpisode))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}

	log.Printf("anim3-api escuchando en puerto %s", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatalf("error iniciando servidor: %v", err)
	}
}
	episode, err := strconv.ParseUint(episodeStr, 10, 32)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{"'episode' debe ser un número"})
		return
	}

	ctx, cancel := withTimeout()
	defer cancel()

	links, err := service.Links(ctx, id, uint(episode))
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiError{
			"No se encontraron enlaces para '" + id + "' ep " + episodeStr + ": " + err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"id":       id,
		"episode":  episode,
		"data":     links,
	})
}

// GET /recent/animes
func handleRecentAnime(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout()
	defer cancel()

	result, err := service.RecentAnime(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, apiError{"Error obteniendo animes recientes: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"data":     result,
	})
}

// GET /recent/episodes
func handleRecentEpisode(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout()
	defer cancel()

	result, err := service.RecentEpisode(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, apiError{"Error obteniendo episodios recientes: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider": "animeflv",
		"data":     result,
	})
}

func parsePage(raw string) uint {
	if raw == "" {
		return 1
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n == 0 {
		return 1
	}
	return uint(n)
}

// corsMiddleware permite requests desde cualquier origen (el PHP en
// InfinityFree consume esto server-side, pero lo dejamos abierto por si
// en algún momento se llama desde el navegador).
func corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next(w, r)
	}
}

func main() {
	service = apianime.NewAnimeFlv()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", corsMiddleware(handleHealth))
	mux.HandleFunc("/search", corsMiddleware(handleSearch))
	mux.HandleFunc("/anime", corsMiddleware(handleAnimeInfo))
	mux.HandleFunc("/links", corsMiddleware(handleLinks))
	mux.HandleFunc("/recent/animes", corsMiddleware(handleRecentAnime))
	mux.HandleFunc("/recent/episodes", corsMiddleware(handleRecentEpisode))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}

	log.Printf("anim3-api escuchando en puerto %s", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatalf("error iniciando servidor: %v", err)
	}
}
