package burp;

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.atomic.AtomicReference;

/** Standalone regression test for exec-device listing / selection plumbing. No test framework required. */
public final class ExecDeviceRegressionTest {
    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        testFetchExecDevices();
        testSetExecDevice();
        System.out.println("PASS: Burp exec-device listing and selection");
    }

    private static void testFetchExecDevices() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/enhanced/exec/devices", exchange -> {
            byte[] response = ("{\"active\":\"kali-01\",\"devices\":["
                    + "{\"id\":\"vps\",\"kind\":\"vps\",\"display_name\":\"VPS (大脑)\",\"online\":true},"
                    + "{\"id\":\"kali-01\",\"kind\":\"node\",\"display_name\":\"机房 Kali\",\"online\":true,\"egress\":\"tor\"},"
                    + "{\"id\":\"home-box\",\"kind\":\"node\",\"display_name\":\"家里台式\",\"online\":false}"
                    + "]}").getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            String base = "http://127.0.0.1:" + server.getAddress().getPort();
            CyberStrikeAIClient.ExecDeviceList list =
                    client.fetchExecDevices(new CyberStrikeAIClient.Config(base, "admin", ""), "test-token");
            check("kali-01".equals(list.active), "active device roundtrip: " + list.active);
            check(list.items.size() == 4, "auto + 3 devices, got " + list.items.size());
            check("auto".equals(list.items.get(0).id), "first entry is the synthetic Auto");
            check("vps".equals(list.items.get(1).id), "vps listed, kept order");
            // Online node keeps its remark, no offline tag, egress appended.
            check(list.items.get(2).label.contains("机房 Kali"), "node remark used");
            check(list.items.get(2).label.contains("tor"), "node egress appended: " + list.items.get(2).label);
            check(!list.items.get(2).label.contains("离线"), "online node not tagged offline");
            // Offline node tagged, no egress.
            check(list.items.get(3).label.contains("离线"), "offline node tagged: " + list.items.get(3).label);
        } finally {
            server.stop(0);
        }
    }

    private static void testSetExecDevice() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicReference<String> method = new AtomicReference<>();
        AtomicReference<String> body = new AtomicReference<>();
        server.createContext("/api/enhanced/exec/select", exchange -> {
            method.set(exchange.getRequestMethod());
            body.set(new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
            byte[] response = "{\"active\":\"kali-01\"}".getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().set("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            CyberStrikeAIClient client = new CyberStrikeAIClient();
            String base = "http://127.0.0.1:" + server.getAddress().getPort();
            CyberStrikeAIClient.Config cfg = new CyberStrikeAIClient.Config(base, "admin", "");
            client.setExecDevice(cfg, "test-token", "kali-01");
            check("PUT".equals(method.get()), "uses PUT, got " + method.get());
            check("kali-01".equals(SimpleJson.extractStringField(body.get(), "device")),
                    "device field roundtrip: " + body.get());

            // Empty/blank selection falls back to "auto".
            client.setExecDevice(cfg, "test-token", "");
            check("auto".equals(SimpleJson.extractStringField(body.get(), "device")),
                    "blank selection becomes auto: " + body.get());
        } finally {
            server.stop(0);
        }
    }
}
