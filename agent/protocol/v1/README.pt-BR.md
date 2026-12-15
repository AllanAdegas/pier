[English](README.md) | Português

# Métricas do host no Pier v1

O leitor experimental vem desligado. O Pier não instala nem inicia um agente. O servidor local sempre usa o coletor integrado. O Go continua responsável pelo inventário do Docker e pelas métricas dos contêineres.

## Configuração do piloto

Defina as variáveis abaixo no painel e reinicie o processo. Com Compose, recrie o contêiner do painel para aplicar as mudanças no ambiente. Substitua os exemplos pelos IDs dos servidores no Pier.

```dotenv
PIER_METRICS_AGENT=1
PIER_METRICS_AGENT_SERVERS=serverid1=shadow,serverid2=prefer
```

- `off` e IDs ausentes da lista mantêm a coleta atual. Definir `PIER_METRICS_AGENT=0` desliga a integração mesmo se a lista estiver inválida.
- `shadow` mantém as leituras do coletor integrado. Registra no log as diferenças absolutas de CPU, memória e disco entre leituras comparáveis com até cinco segundos de diferença. Não duplica o histórico nem os alertas.
- `prefer` usa as seções válidas e recorre ao coletor integrado nas ausentes. Se o arquivo for inválido, o Go coleta ambas as seções. Uma falha do Docker continua interrompendo a coleta.

A API, os alertas e o histórico compartilham a coleta. O piloto acrescenta no máximo uma leitura de arquivo com prazo de um segundo dentro do limite atual de 30 segundos. Uma falha na conexão SSH afeta as duas fontes. O cache de cinco segundos continua valendo.

## Contrato do arquivo

Publique um único objeto JSON em UTF-8 por renomeação atômica em `/run/pier-agent/metrics-v1.json`. Use um diretório protegido e legível pelo usuário SSH. O arquivo deve ser regular e ter até 1 MiB. O Pier usa a conexão SSH existente. O arquivo não pode indicar comandos, credenciais, caminhos para abrir ou IDs de servidores.

Consulte o [esquema](metrics.schema.json) e os exemplos [completo](examples/complete.json), [parcial](examples/partial.json) e [inválido](examples/invalid.json). Os horários são fixos para os testes. O diretório de exemplo é `/data/pier`.

- Defina `version` como 1. Campos desconhecidos são ignorados. Gere um novo `boot_id` aleatório de 16 bytes em hexadecimal minúsculo a cada início do agente. Incremente `sequence` a partir de 1 por publicação. O leitor valida esses campos sem guardar os valores entre leituras.
- Use um único `collected_at` em UTC no formato RFC 3339 terminado em Z e o intervalo real da medição em segundos, maior que zero e até 15. No momento da leitura, a amostra pode ter até 15 segundos de idade ou estar até dois segundos à frente do painel. Leituras combinadas conservam o horário mais antigo.
- Omita capacidades sem suporte. Cada seção suportada contém `data` ou `"error": "unavailable"`. Preserve valores medidos iguais a zero. Contadores obrigatórios ausentes ou inválidos invalidam o arquivo.
- A CPU do host é uma porcentagem de 0 a 100. Informe tempo ativo em segundos, carga média de 1, 5 e 15 minutos e memória e swap em bytes. A RAM usada é o total menos MemAvailable do Linux. Memória disponível e swap usada devem respeitar seus respectivos totais.
- Os contadores de disco representam em bytes o sistema de arquivos que contém o diretório de dados configurado. O espaço disponível exclui blocos reservados. A soma do uso e do disponível não pode exceder o total. Use em `data_dir_sha256` o SHA-256 hexadecimal minúsculo da sequência UTF-8 exata do diretório, sem quebra de linha no fim. Se o valor divergir, o Go faz a leitura de disco.
