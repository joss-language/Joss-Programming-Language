#WebSockets

[Índice](README.md) · Antes: [HTTP](CONTROLADORES.md), [fechamentos](FUNCIONES.md) · Depois: [concurrency](CONCURRENCIA.md)

Um WebSocket mantém uma conexão aberta para troca de mensagens em ambas as direções. Use-o para bate-papo ou atualizações contínuas; uma consulta específica pode ser resolvida com HTTP. Os exemplos são fragmentos para o servidor integrado.

Abra a conexão com `GET`, `Sec-WebSocket-Version: 13` e uma chave `Sec-WebSocket-Key` de 16 bytes codificada em Base64. O servidor retorna HTTP 400 se o método ou o formato da chave for inválido. Se a versão estiver ausente ou for incompatível, retorna HTTP 426 e indica a versão 13.

As rotas aceitam parâmetros dinâmicos. O primeiro argumento do manipulador é a conexão e então os parâmetros são injetados em ordem.```joss
Router::ws("/rooms/{room}/users/{id}", "ChatController@connect")

public class ChatController {
    public func connect(WebSocket $ws, string $room, string $id) {
        $ws->onMessage(func(string $message) {
            $ws->send($message)
        })
    }
}
```
Os retornos de chamada registrados com `onMessage` capturam o ambiente léxico do
manipulador. `$ws`, parâmetros de caminho e variáveis locais seguem
disponível após o manipulador terminar. O estado capturado é preservado
entre mensagens e suas invocações são serializadas:```joss
public func connect(WebSocket $ws) {
    $count = 0
    $ws->onMessage(func(string $message) {
        $count = $count + 1
        $ws->send("Mensaje " . $count . ": " . $message)
    })
}
```
Cada fechamento retém sua própria captura. Não presuma que onClose veja realocações locais feitas por outro encerramento onMessage.

Cada conexão nativa mantém os callbacks em um objeto `JossWsConnection` independente. O servidor reúne os fragmentos de texto antes de chamar `onMessage`. Aceita mensagens de até 1 MiB, valida UTF-8 e responde a ping entre fragmentos. O fechamento libera as inscrições e chama `onClose` uma única vez. O código de fechamento é 1002 para erro de protocolo, 1003 para mensagem binária, 1007 para texto inválido e 1009 para excesso de tamanho.

A conexão expõe:

- `send($message)`: envia uma mensagem e retorna se a escrita foi bem sucedida.
- `onMessage($callback)`: registra o retorno de chamada da mensagem.
- `onClose($callback)`: registra a limpeza que sempre é executada quando finalizada.
- `subscribe($channel)` / `unsubscribe($channel)`: gerencia canais locais.
- `publish($channel, $message)`: publica para os demais membros do canal.
- `WebSocket::subscriberCount($channel)`: retorna o número de conexões
  assinantes ativos do canal.
- `close()`: na verdade fecha o soquete.

`WebSocket::publish($channel, $message)` publica para todos os membros e pode
ser invocado a partir de manipuladores HTTP. As assinaturas são excluídas automaticamente
ao fechar a conexão. `WebSocket::broadcast()` preserva o hub global
histórico.

Os canais são locais para o processo. Uma implantação com múltiplas réplicas requer
sessões fixas e um backplane externo de pub/sub, ou você deve manter um único
réplica para funções de sala.

O servidor integrado, incluindo o servidor standalone `std/http`, mantém a
conexão ativa com frames ping e responde aos frames pong do cliente. Uma
conexão sem atividade é fechada ao atingir o timeout configurado. Os valores
padrão e os limites de mensagem são configuráveis:

```env
WS_MAX_MESSAGE_BYTES="8388608"
WS_IDLE_TIMEOUT_SECONDS="120"
WS_PING_INTERVAL_SECONDS="30"
```
A atualização ocorre antes do middleware HTTP normal. Para autenticação dentro do soquete, valide o JWT com `Auth::validateToken($token)`; o tempo de execução preenche novamente a sessão usada por `Auth::user()`.

Com `TLS_CERT_FILE` e `TLS_KEY_FILE`, o servidor integrado oferece `wss`. Um proxy reverso ainda é válido e deve encaminhar `Upgrade` e `Connection`.
