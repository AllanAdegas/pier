[English](README.md) | Português

# Agente de métricas do Pier (experimento)

Um processo Linux pequeno que grava as leituras de CPU, memória, swap, carga, tempo ativo e disco do host em `/run/pier-agent/metrics-v1.json`. O Pier pode ler esse arquivo pela conexão SSH que já usa. Veja no [protocolo](protocol/v1/README.pt-BR.md) o formato do arquivo e a configuração do painel.

Este é um protótipo de laboratório. O Pier não o compila, distribui, instala nem inicia, e o painel não precisa de Rust. Existe um coletor equivalente em Go em `tools/metricsagent/`, usado só para comparação.

## Segurança

- Roda com um usuário dedicado e se recusa a iniciar como root. Não precisa de capabilities, de acesso ao Docker nem de credenciais do Pier.
- Não abre porta de rede e não aceita comandos.
- O diretório de saída precisa já existir, pertencer a esse usuário e não dar escrita ao grupo nem acesso aos demais (`0750`). O arquivo é `0640`: para permitir a leitura, coloque o usuário SSH no mesmo grupo.
- Só um processo pode gravar por vez. Cada publicação substitui o arquivo inteiro.

## Configuração

| Variável | Padrão | Significado |
|---|---|---|
| `PIER_AGENT_DATA_DIR` | `/data/pier` | Caminho absoluto cujo sistema de arquivos é medido. Deve ser igual ao diretório de dados do servidor no Pier. |
| `PIER_AGENT_INTERVAL_MS` | `5000` | Tempo entre leituras, de 250 a 10000. |

## Compilar e testar

O `rust-toolchain.toml` fixa a versão do Rust e os dois alvos Linux. O vinculador vem com a toolchain.

```sh
cd agent
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked
cargo build --release --locked --target aarch64-unknown-linux-musl
cargo build --release --locked --target x86_64-unknown-linux-musl
```

## Laboratório

Com o binário de release compilado para a arquitetura do seu Docker e a imagem `nginx:alpine` já presente, o laboratório compara o agente Rust, o agente Go e os comandos que o Pier executa hoje. Os contêineres ficam sem rede, sem capabilities e com o sistema de arquivos somente leitura.

```sh
sh agent/lab.sh
PIER_AGENT_INTERVAL_MS=250 SAMPLES=100 sh agent/lab.sh
```
