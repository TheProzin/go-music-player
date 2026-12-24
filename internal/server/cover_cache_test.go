package server

import (
	"fmt"
	"testing"

	"go-music-player/internal/config"
)

// O cache de capas não pode crescer só por contagem: 96 capas de 8 MiB dariam
// centenas de MB de RSS. O teto por bytes precisa ser respeitado.
func TestStoreCoverRespeitaTetoDeBytes(t *testing.T) {
	s := New(nil, config.Config{}, "")
	entry := coverEntry{data: make([]byte, 1<<20), mime: "image/jpeg"}

	for i := 0; i < 100; i++ {
		s.storeCover(fmt.Sprintf("id-%d", i), entry)
	}

	if len(s.coverCache) > coverCacheMax {
		t.Fatalf("cache com %d capas, teto %d", len(s.coverCache), coverCacheMax)
	}
	if s.coverBytes > coverCacheBytesMax {
		t.Fatalf("cache com %d bytes, teto %d", s.coverBytes, coverCacheBytesMax)
	}
	if s.coverBytes != int64(len(s.coverCache))*(1<<20) {
		t.Fatalf("contabilidade de bytes inconsistente: %d bytes para %d capas", s.coverBytes, len(s.coverCache))
	}
	// A mais nova precisa estar presente; as mais antigas foram despejadas.
	if _, ok := s.coverCache["id-99"]; !ok {
		t.Fatal("capa mais recente foi despejada")
	}
	if _, ok := s.coverCache["id-0"]; ok {
		t.Fatal("capa mais antiga não foi despejada")
	}
}

// Uma capa maior que o teto não pode limpar o cache inteiro para caber.
func TestStoreCoverMaiorQueTetoNaoEsvaziaCache(t *testing.T) {
	s := New(nil, config.Config{}, "")
	small := coverEntry{data: make([]byte, 1<<20)}
	s.storeCover("pequena", small)

	huge := coverEntry{data: make([]byte, coverCacheBytesMax+1)}
	s.storeCover("gigante", huge)

	if _, ok := s.coverCache["pequena"]; !ok {
		t.Fatal("capa pequena foi descartada por causa da gigante")
	}
	if _, ok := s.coverCache["gigante"]; ok {
		t.Fatal("capa maior que o teto não deveria entrar no cache")
	}
}
