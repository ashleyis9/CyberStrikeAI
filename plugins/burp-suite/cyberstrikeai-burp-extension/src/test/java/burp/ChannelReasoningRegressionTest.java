package burp;

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/** Standalone regression test for AI-channel / thinking-mode plumbing; see README for commands. No test framework required. */
public final class ChannelReasoningRegressionTest {
    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        testSimpleJsonObjectExtraction();
        testFetchAIChannels();
        testStreamTestPayload();
        System.out.println("PASS: Burp AI-channel listing, thinking-mode options, and stream payload");
    }

    private static void testSimpleJsonObjectExtraction() {
        String config = "{\"ai\":{\"default_channel\":\"primary\",\"channels\":{"
                + "\"primary\":{\"name\":\"Primary Channel\",\"model\":\"gpt-4.1\"},"
                + "\"backup\":{\"name\":\"Backup Channel\",\"model\":\"claude-sonnet\"}"
                + "}}}";
        String aiObj = SimpleJson.extractObjectField(config, "ai");
        check(!aiObj.isEmpty(), "extractObjectField finds ai object");
        check("primary".equals(SimpleJson.extractStringField(aiObj, "default_channel")), "default_channel roundtrip");
        String channelsObj = SimpleJson.extractObjectField(aiObj, "channels");
        Map<String, String> channels = SimpleJson.extractObjectMembers(channelsObj);
        check(channels.size() == 2, "two channels parsed, got " + channels.size());
        check("Primary Channel".equals(SimpleJson.extractStringField(channels.get("primary"), "name")), "primary channel name");
        check("claude-sonnet".equals(SimpleJson.extractStringField(channels.get("backup"), "model")), "backup channel model");
    }

    private static void testFetchAIChannels() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/config", exchange -> {
            byte[] response = ("{\"ai\":{\"default_channel\":\"primary\",\"channels\":{"
                    + "\"primary\":{\"name\":\"Primary Channel\",\"model\":\"gpt-4.1\"},"
                    + "\"backup\":{\"name\":\"Backup Channel\",\"model\":\"claude-sonnet\"}"
                    + "}}}").getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            String base = "http://127.0.0.1:" + server.getAddress().getPort();
            List<CyberStrikeAIClient.ChannelOption> channels =
                    client.fetchAIChannels(new CyberStrikeAIClient.Config(base, "admin", ""), "test-token");
            check(channels.size() == 3, "default + 2 channels, got " + channels.size());
            check("".equals(channels.get(0).id), "first entry is the Default placeholder");
            check("backup".equals(channels.get(1).id), "channels sorted by id, backup first");
            check("primary".equals(channels.get(2).id), "channels sorted by id, primary last");
            check(channels.get(2).label.contains("默认"), "default channel label marked");
        } finally {
            server.stop(0);
        }
    }

    private static void testStreamTestPayload() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicReference<String> lastBody = new AtomicReference<>();
        server.createContext("/api/eino-agent/stream", exchange -> {
            String body = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            lastBody.set(body);
            byte[] response = "data: {\"type\":\"done\"}\n\n".getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "text/event-stream");
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            String base = "http://127.0.0.1:" + server.getAddress().getPort();
            CyberStrikeAIClient.Config cfg = new CyberStrikeAIClient.Config(base, "admin", "");

            CountDownLatch done = new CountDownLatch(1);
            client.streamTest(cfg, "test-token", "hello", "", "",
                    CyberStrikeAIClient.AgentMode.SINGLE, "backup", "on", "high",
                    new CyberStrikeAIClient.StreamListener() {
                        public void onEvent(String type, String message, String rawJson) {}
                        public void onError(String message, Exception e) { done.countDown(); }
                        public void onDone() { done.countDown(); }
                    });
            check(done.await(5, TimeUnit.SECONDS), "stream completed within timeout");
            String body = lastBody.get();
            check(body != null, "request body captured");
            check("backup".equals(SimpleJson.extractStringField(body, "aiChannelId")), "aiChannelId roundtrip: " + body);
            String reasoningObj = SimpleJson.extractObjectField(body, "reasoning");
            check(!reasoningObj.isEmpty(), "reasoning object present: " + body);
            check("on".equals(SimpleJson.extractStringField(reasoningObj, "mode")), "reasoning mode roundtrip");
            check("high".equals(SimpleJson.extractStringField(reasoningObj, "effort")), "reasoning effort roundtrip");

            // Second call with everything empty: neither field should be serialized.
            CountDownLatch done2 = new CountDownLatch(1);
            client.streamTest(cfg, "test-token", "hello", "", "",
                    CyberStrikeAIClient.AgentMode.SINGLE, "", "", "",
                    new CyberStrikeAIClient.StreamListener() {
                        public void onEvent(String type, String message, String rawJson) {}
                        public void onError(String message, Exception e) { done2.countDown(); }
                        public void onDone() { done2.countDown(); }
                    });
            check(done2.await(5, TimeUnit.SECONDS), "second stream completed within timeout");
            String body2 = lastBody.get();
            check(!body2.contains("aiChannelId"), "aiChannelId omitted when empty: " + body2);
            check(!body2.contains("reasoning"), "reasoning omitted when empty: " + body2);
        } finally {
            server.stop(0);
        }
    }
}
