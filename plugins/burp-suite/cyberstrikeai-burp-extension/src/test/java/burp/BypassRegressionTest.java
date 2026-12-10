package burp;

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.atomic.AtomicReference;

/** Standalone regression test for bypass ask / history / clear plumbing. */
public final class BypassRegressionTest {
    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicReference<String> askBody = new AtomicReference<>();
        AtomicReference<String> clearBody = new AtomicReference<>();
        AtomicReference<String> historyQuery = new AtomicReference<>();
        String turns = "\"turns\":[{\"role\":\"user\",\"content\":\"why?\"},{\"role\":\"assistant\",\"content\":\"**because**\\nreasons\"}]";
        server.createContext("/api/enhanced/bypass/ask", ex -> {
            askBody.set(new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
            reply(ex, "{\"answer\":\"**because**\\nreasons\"," + turns + "}");
        });
        server.createContext("/api/enhanced/bypass/history", ex -> {
            historyQuery.set(ex.getRequestURI().getRawQuery());
            reply(ex, "{" + turns + "}");
        });
        server.createContext("/api/enhanced/bypass/clear", ex -> {
            clearBody.set(new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
            reply(ex, "{\"cleared\":1}");
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            CyberStrikeAIClient.Config cfg = new CyberStrikeAIClient.Config(
                    "http://127.0.0.1:" + server.getAddress().getPort(), "admin", "");

            CyberStrikeAIClient.BypassResult r = client.askBypass(cfg, "t", "ch1", "conv-1", "run 1", "line1\n\"q\"", "why?");
            check(r.answer.contains("because") && r.answer.contains("\n"), "answer parsed: " + r.answer);
            check(r.turns.size() == 2 && "assistant".equals(r.turns.get(1).role), "turns parsed");
            String b = askBody.get();
            check("conversation".equals(SimpleJson.extractStringField(b, "scopeId")), "scopeId fixed: " + b);
            check("conversation".equals(SimpleJson.extractStringField(b, "blockKind")), "blockKind fixed: " + b);
            check("conv-1".equals(SimpleJson.extractStringField(b, "conversationId")), "conversationId: " + b);
            check("ch1".equals(SimpleJson.extractStringField(b, "channelId")), "channelId: " + b);
            check("why?".equals(SimpleJson.extractStringField(b, "question")), "question: " + b);
            check(b.contains("line1\\n\\\"q\\\""), "content escaped: " + b);

            List<CyberStrikeAIClient.BypassTurn> h = client.fetchBypassHistory(cfg, "t", "conv-1");
            check(h.size() == 2, "history size");
            check(historyQuery.get().contains("conversationId=conv-1") && historyQuery.get().contains("scopeId=conversation"),
                    "history query: " + historyQuery.get());

            client.clearBypass(cfg, "t", "conv-1");
            check("conv-1".equals(SimpleJson.extractStringField(clearBody.get(), "conversationId")), "clear body: " + clearBody.get());

            check(BypassDialog.renderTurnsHtml(h).contains("<b>because</b>"), "markdown rendered");
            check(BypassDialog.clipTail(new String(new char[70000]).replace('\0', 'x')).length() == BypassDialog.MAX_CONTEXT_CHARS,
                    "context clipped to tail");
        } finally {
            server.stop(0);
        }
        System.out.println("PASS: Burp bypass ask/history/clear");
    }

    private static void reply(com.sun.net.httpserver.HttpExchange ex, String json) throws java.io.IOException {
        byte[] r = json.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json");
        ex.sendResponseHeaders(200, r.length);
        ex.getResponseBody().write(r);
        ex.close();
    }
}
