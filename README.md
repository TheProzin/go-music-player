# go-music-player

<p align="center">
  <img src="assets/icon.png" width="180" alt="Gopher músico">
</p>

Player de música com servidor em Go, no mesmo estilo do `go-ocm`: **um único
binário**, SQLite para a biblioteca, UI web servida pelo próprio processo e
streaming HTTP com suporte a `Range`.

O áudio é decodificado pelo **navegador** (`<audio>`), então o processo Go não
carrega a biblioteca nem a engine de áudio em memória.

## Arquitetura

```
Navegador (UI + decodificação de áudio)
        │  HTTP / Range
        ▼
  go-music-player serve  (Go: HTTP + scanner + SQLite)
        │
        ▼
  arquivos de áudio no disco
```

- Biblioteca indexada em SQLite (WAL). As capas ficam numa tabela `covers`
  separada (mantém a tabela `tracks` pequena e as consultas rápidas).
- Busca full-text com FTS5, com filtro por campo (`título`, `artista`, `álbum`)
  ou em tudo, em vez de `LIKE` na tabela toda.
- Páginas de artista e álbum com capa, contagem, duração e botões de tocar /
  aleatório; o filtro fica na URL (`#/album/...`, `#/artist/...`).
- Scan com pool de 4 workers; tags lidas em Go puro (`dhowden/tag`) e duração
  via `ffprobe` (opcional). Gravação em lotes numa transação e remoção de
  faixas que não existem mais nas pastas escaneadas.
- Streaming com `http.ServeContent`: seek funciona via HTTP `Range`.
- Respostas JSON/HTML comprimidas com gzip e `/api/library` em cache até o
  próximo scan.
- Capas com thumbnail de ~200px (`/api/cover/{id}?thumb=1`) para reduzir o
  consumo de memória do navegador.
- UI em HTML/CSS/JS puro, sem framework e sem Electron. A lista de faixas é
  renderizada em blocos de 150 ao rolar.
- Modo aleatório opera sobre a fila atual: ligar mantém o conjunto de faixas
  (só embaralha o que ainda vai tocar, preservando o que já passou) e desligar
  devolve exatamente a ordem anterior — inclusive depois de recarregar a página.
- Clique na faixa da barra inferior para abrir o player grande, com capa, a
  fila de reprodução à direita (estilo Elisa) e atalho para abrir a pasta da
  faixa atual.
- Fila editável: cada item tem “tocar em seguida” e “remover da fila”; álbuns e
  artistas podem ser enfileirados inteiros logo depois da faixa atual
  (`⏭ Tocar em seguida`) ou no fim (`＋ Ao fim da fila`) sem descartar a fila.
- Arrastar pelo número da faixa reordena a fila; segurar uma faixa (ou clicar
  com o botão direito) abre um menu com tocar em seguida / adicionar ao fim /
  abrir na pasta / ir ao álbum ou artista.
- Aviso rápido (toast) para cada ação na fila, com “Desfazer” ao remover e
  “Ver fila” para abrir a fila sem trocar de tela.
- “A seguir: <faixa>” no player grande e modo “pausar após esta faixa”
  (uma vez só), no cabeçalho da fila.
- Faixas recentes ficam em memória (Blob, até 4 faixas e 120 MB no total; a
  faixa atual nunca é despejada) e a reprodução se recupera sozinha de quedas
  curtas de rede, retomando a posição.

## Rodando

As pastas ficam em `config.json` (criado automaticamente no primeiro uso). Edite
`dirs` com uma ou mais pastas e depois só rode os comandos:

```json
{
  "addr": "127.0.0.1:7080",
  "db": "./go-music-player.db",
  "dirs": [
    "/caminho/da/musica",
    "~/Outra Pasta"
  ],
  "ffprobe": "auto"
}
```

```bash
cd /var/www/html/go-music-player
make build

# indexa as pastas do config.json
./bin/go-music-player scan

# sobe o servidor
./bin/go-music-player serve
```

Abra <http://127.0.0.1:7080>. Pelo botão **⚙** você adiciona/remove as pastas
na tela de configuração (salva direto no `config.json`) e o botão **Escanear**
dispara o scan pelo navegador e mostra o progresso.

Na mesma tela, **Iniciar com o sistema** cria ou remove
`${XDG_CONFIG_HOME:-$HOME/.config}/autostart/go-music-player.desktop`. O arquivo
só é reescrito quando o conteúdo muda (o `mtime` é preservado) e o campo `Exec`
aponta para `$APPIMAGE`, quando definido, ou para o próprio binário. Executáveis
em montagens efêmeras (`/tmp/.mount_*`, `/tmp/appimage_extracted_*`) são
recusados com uma mensagem de erro. Iniciado pelo autostart do sistema, o
launcher não abre a aba do navegador (nem rouba foco no login); a interface
continua disponível pela bandeja do sistema.

Flags (todas sobrepõem o `config.json` quando informadas):

| flag       | config   | descrição                              |
|------------|----------|----------------------------------------|
| `-config`  | `./config.json` | arquivo de configuração          |
| `-addr`    | `addr`   | endereço HTTP                          |
| `-db`      | `db`     | arquivo SQLite                         |
| `-dir`     | `dirs`   | diretório único (em vez de `dirs`)     |
| `-ffprobe` | `ffprobe`| `auto`, `off` ou caminho do `ffprobe`  |
| `-tray`    | —        | ícone na bandeja (`-tray=false` desliga) |

Formatos: mp3, flac, m4a/mp4/aac, ogg/oga/opus, wav, wma, aiff, webm.

### Ícone na bandeja e aba única

O `serve` publica um ícone na bandeja do sistema (StatusNotifierItem/D-Bus) com o
menu **Abrir no navegador** e **Fechar go-music-player** — dá para encerrar o
servidor pelo ícone, sem linha de comando. Use `-tray=false` (ou
`GO_TRAY_DISABLED=1`) para desligar.

Enquanto a aba está aberta, a interface manda heartbeat para `/api/ui/*`. O
launcher dos pacotes consulta `/api/ui/open-intent` e **não abre uma segunda aba**
se a aplicação já estiver aberta (só avisa e faz a aba existente piscar o título).
Se o servidor já estiver rodando, o launcher também não inicia outro processo.

## API

| método | rota                | descrição                          |
|--------|---------------------|------------------------------------|
| GET    | `/api/status`       | estatísticas + estado do scan      |
| GET    | `/api/ui/open-intent` | `open`/`skip` (aba já aberta?)   |
| POST   | `/api/ui/ping`      | heartbeat da aba                   |
| GET    | `/api/ui/state`     | abas ativas / pedido de foco       |
| GET    | `/api/library`      | artistas e álbuns                  |
| GET    | `/api/tracks`       | faixas (`q`, `field`, `artist`, `album`, `limit`, `offset`) |
| GET    | `/api/tracks/{id}`  | metadados de uma faixa             |
| POST   | `/api/open/{id}`    | abre a faixa no gerenciador de arquivos |
| GET    | `/api/stream/{id}`  | áudio com suporte a `Range`        |
| GET    | `/api/cover/{id}`   | capa embutida (`?thumb=1` ou `?size=N` reduz) |
| POST   | `/api/scan`         | inicia scan (`?dir=` opcional)     |
| GET    | `/api/scan`         | progresso do scan                  |
| GET    | `/api/config`       | configuração atual                 |
| PUT    | `/api/config`       | atualiza pastas/`ffprobe` e salva  |
| GET    | `/api/autostart`    | estado da inicialização automática |
| POST   | `/api/autostart`    | ativa/desativa (`{"enabled":bool}`) |

## Consumo de memória (medido)

Ambiente: Go 1.27, Linux, biblioteca de teste com mp3/flac/opus + 1 arquivo
real de ~29 MB.

| momento                       | RSS     | PSS     |
|-------------------------------|---------|---------|
| idle                          | ~12 MB  | ~11 MB  |
| durante scan via API          | ~15 MB  | ~14 MB  |
| durante streaming de 30 MB    | ~15 MB  | ~14 MB  |

Comparação com o Elisa no mesmo ambiente: ~572 MB RSS / ~558 MB PSS (com
~118 MB em swap), sendo ~500 MB de heap anônimo do modelo QML/VLC.

Observações:

- O custo do decode/UI fica no navegador já aberto, não no processo Go.
- `ffprobe` roda como processo filho por arquivo durante o scan (custo
  transitório); use `-ffprobe off` se não precisar de duração.
- A memória cresce pouco após o scan: a biblioteca fica no SQLite, não em RAM.

## Desenvolvimento

```bash
make tidy    # go mod tidy
make vet     # go vet ./...
make test    # go test ./...
make clean   # remove bin/, dist/ e o banco padrão
```

## Pacotes (.deb + AppImage)

```bash
make package    # gera .deb + AppImage (requer dpkg-deb; baixa o appimagetool na 1a vez)
make deb        # apenas o .deb
make appimage   # apenas o AppImage
```

Os artefatos ficam em `dist/`. A versão vem de `VERSION`, por padrão `0.1.0`
(`make package VERSION=0.2.0`).

O pacote desktop inclui um launcher que sobe o servidor e abre a UI no
navegador. A configuração fica em `~/.config/go-music-player/config.json` e a
biblioteca em `~/.local/share/go-music-player/library.db`. Também é possível
chamar `./package.sh [deb|appimage|all]` diretamente.

## Créditos

O ícone usa a arte **"DJ Gopher with Musical Notes"**, adicionada ao projeto.
Por ser derivada do Gopher original, mantém-se o crédito a **Renée French**
(licença [CC BY 3.0](https://creativecommons.org/licenses/by/3.0/)).
