package burp;

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.atomic.AtomicReference;

/** Standalone regression test for trust state parsing and the setTrust request. */
public final class TrustRegressionTest {
    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicReference<String> method = new AtomicReference<>();
        AtomicReference<String> body = new AtomicReference<>();
        server.createContext("/api/enhanced/exec/devices", ex -> reply(ex,
                "{\"active\":\"auto\",\"devices\":["
                        + "{\"id\":\"vps\",\"online\":true,\"trust_eligible\":false,\"trusted\":false},"
                        + "{\"id\":\"kali-01\",\"online\":true,\"trust_eligible\":true,\"trusted\":true,\"trust_expires_at\":1893456000000}"
                        + "]}"));
        server.createContext("/api/enhanced/exec/trust", ex -> {
            method.set(ex.getRequestMethod());
            body.set(new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
            reply(ex, "{\"ok\":true}");
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            CyberStrikeAIClient.Config cfg = new CyberStrikeAIClient.Config(
                    "http://127.0.0.1:" + server.getAddress().getPort(), "admin", "");

            CyberStrikeAIClient.ExecDeviceList list = client.fetchExecDevices(cfg, "t");
            CyberStrikeAIClient.ExecDevice node = list.items.get(2);
            check(node.trusted && node.trustEligible, "node trust flags parsed");
            check(node.trustExpiresAt == 1893456000000L, "trust_expires_at parsed: " + node.trustExpiresAt);
            check(node.isNode() && !list.items.get(1).isNode() && !list.items.get(0).isNode(), "only nodes are trust targets");
            check(TrustDialog.describeState(node).contains("TRUST"), "state text: " + TrustDialog.describeState(node));

            client.setTrust(cfg, "t", "kali-01", true, 3600, "conv-1");
            check("POST".equals(method.get()), "uses POST, got " + method.get());
            check("kali-01".equals(SimpleJson.extractStringField(body.get(), "device")), "device: " + body.get());
            check("on".equals(SimpleJson.extractStringField(body.get(), "action")), "action on: " + body.get());
            check(body.get().contains("\"ttl_seconds\":3600"), "ttl: " + body.get());
            check("conv-1".equals(SimpleJson.extractStringField(body.get(), "conversation_id")), "conv id: " + body.get());

            client.setTrust(cfg, "t", "kali-01", false, 3600, "");
            check("off".equals(SimpleJson.extractStringField(body.get(), "action")), "action off: " + body.get());
            check(body.get().contains("\"ttl_seconds\":0"), "ttl zero on off: " + body.get());

            boolean threw = false;
            try {
                client.setTrust(cfg, "t", "vps", true, 60, "");
            } catch (java.io.IOException e) {
                threw = true;
            }
            check(threw, "vps/auto rejected client-side");
        } finally {
            server.stop(0);
        }
        System.out.println("PASS: Burp trust panel plumbing");
    }

    private static void reply(com.sun.net.httpserver.HttpExchange ex, String json) throws java.io.IOException {
        byte[] r = json.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json");
        ex.sendResponseHeaders(200, r.length);
        ex.getResponseBody().write(r);
        ex.close();
    }
}
