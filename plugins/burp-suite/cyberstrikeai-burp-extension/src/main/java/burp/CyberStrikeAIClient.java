package burp;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.SocketTimeoutException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;

final class CyberStrikeAIClient {

    private static final int AUTH_CONNECT_TIMEOUT_MS = 4_000;
    private static final int AUTH_READ_TIMEOUT_MS = 5_000;
    /** login + validate 整段上限，避免两次读超时叠加拖到半分钟 */
    private static final int AUTH_OVERALL_TIMEOUT_MS = 10_000;
    private static final int DEFAULT_READ_TIMEOUT_MS = 15_000;

    private final AtomicReference<HttpURLConnection> activeConnection = new AtomicReference<>();
    private final AtomicReference<Thread> activeThread = new AtomicReference<>();

    static final class Config {
        final String baseUrl; // e.g. http://127.0.0.1:8080
        final String username;
        final String password;

        Config(String baseUrl, String username, String password) {
            this.baseUrl = baseUrl;
            this.username = username.trim();
            this.password = password;
        }
    }

    enum AgentMode {
        SINGLE("Pi Single", "/api/eino-agent/stream", null),
        DEEP("Deep (DeepAgent)", "/api/multi-agent/stream", "deep"),
        PLAN_EXECUTE("Plan-Execute", "/api/multi-agent/stream", "plan_execute"),
        SUPERVISOR("Supervisor", "/api/multi-agent/stream", "supervisor");

        final String displayName;
        final String streamPath;
        final String orchestration;

        AgentMode(String displayName, String streamPath, String orchestration) {
            this.displayName = displayName;
            this.streamPath = streamPath;
            this.orchestration = orchestration;
        }
    }

    static final class ProjectOption {
        final String id;
        final String label;

        ProjectOption(String id, String label) {
            this.id = id == null ? "" : id;
            this.label = label == null || label.isEmpty() ? this.id : label;
        }

        @Override
        public String toString() {
            return label.isEmpty() ? "(无)" : label;
        }
    }

    static final class RoleOption {
        final String name;
        final String label;

        RoleOption(String name, String label) {
            this.name = name == null ? "" : name;
            this.label = label == null || label.isEmpty() ? (this.name.isEmpty() ? "默认" : this.name) : label;
        }

        @Override
        public String toString() {
            return label;
        }
    }

    static final class ChannelOption {
        final String id;
        final String label;

        ChannelOption(String id, String label) {
            this.id = id == null ? "" : id;
            this.label = label == null || label.isEmpty() ? (this.id.isEmpty() ? "默认" : this.id) : label;
        }

        @Override
        public String toString() {
            return label;
        }
    }

    /** Thinking mode: follow channel default, force off, force on. Empty id = follow default. */
    static final class ReasoningOption {
        final String id;
        final String label;

        ReasoningOption(String id, String label) {
            this.id = id == null ? "" : id;
            this.label = label;
        }

        @Override
        public String toString() {
            return label;
        }
    }

    static final ReasoningOption[] REASONING_MODES = {
            new ReasoningOption("", "跟随默认"),
            new ReasoningOption("off", "关闭"),
            new ReasoningOption("on", "开启"),
    };

    /** Thinking strength, 8 levels; must match Web/browser-extension REASONING_EFFORTS. */
    static final ReasoningOption[] REASONING_EFFORTS = {
            new ReasoningOption("", "默认"),
            new ReasoningOption("minimal", "Minimal"),
            new ReasoningOption("low", "Low"),
            new ReasoningOption("medium", "Medium"),
            new ReasoningOption("high", "High"),
            new ReasoningOption("xhigh", "X-High"),
            new ReasoningOption("max", "Max"),
            new ReasoningOption("ultra", "Ultra"),
    };

    /**
     * Execution device: VPS (brain) or a local execution node.
     * {@code id} is "auto" / "vps" / node name; this maps to the global
     * server-side selection via PUT /api/enhanced/exec/select.
     */
    static final class ExecDevice {
        final String id;
        final String label;
        /** Trust state (only meaningful for nodes). */
        final boolean trusted;
        final boolean trustEligible;
        /** Unix ms when trust auto-expires; 0 = no auto-fallback. */
        final long trustExpiresAt;
        final boolean online;

        ExecDevice(String id, String label) {
            this(id, label, false, false, 0L, true);
        }

        ExecDevice(String id, String label, boolean trusted, boolean trustEligible, long trustExpiresAt, boolean online) {
            this.id = id == null ? "" : id;
            this.label = label == null || label.isEmpty() ? (this.id.isEmpty() ? "Auto" : this.id) : label;
            this.trusted = trusted;
            this.trustEligible = trustEligible;
            this.trustExpiresAt = trustExpiresAt;
            this.online = online;
        }

        boolean isNode() {
            return !id.isEmpty() && !"vps".equals(id) && !"auto".equals(id);
        }

        @Override
        public String toString() {
            return label;
        }
    }

    interface StreamListener {
        void onEvent(String type, String message, String rawJson);
        void onError(String message, Exception e);
        void onDone();
    }

    boolean hasActiveRequest() {
        return activeConnection.get() != null;
    }

    void cancelActiveRequest() {
        HttpURLConnection conn = activeConnection.getAndSet(null);
        if (conn != null) {
            try {
                conn.disconnect();
            } catch (Exception ignored) {
            }
        }
        Thread t = activeThread.getAndSet(null);
        if (t != null) {
            t.interrupt();
        }
    }

    String loginAndValidate(Config cfg) throws IOException {
        Thread worker = Thread.currentThread();
        java.util.Timer deadline = new java.util.Timer("CyberStrikeAI-AuthDeadline", true);
        deadline.schedule(new java.util.TimerTask() {
            @Override
            public void run() {
                worker.interrupt();
                cancelActiveRequest();
            }
        }, AUTH_OVERALL_TIMEOUT_MS);
        try {
            String token = login(cfg.baseUrl, cfg.username, cfg.password);
            if (Thread.interrupted()) {
                throw timeoutIOException();
            }
            validate(cfg.baseUrl, token);
            if (Thread.interrupted()) {
                throw timeoutIOException();
            }
            return token;
        } catch (SocketTimeoutException e) {
            throw timeoutIOException();
        } finally {
            deadline.cancel();
        }
    }

    private static IOException timeoutIOException() {
        return new IOException("Connection timed out (~" + (AUTH_OVERALL_TIMEOUT_MS / 1000)
                + "s). Check host/port and HTTPS checkbox.");
    }

    private void trackConnection(HttpURLConnection conn) {
        activeThread.set(Thread.currentThread());
        activeConnection.set(conn);
    }

    private void releaseConnection(HttpURLConnection conn) {
        if (activeConnection.compareAndSet(conn, null)) {
            activeThread.set(null);
        }
    }

    private static boolean isCancelled(Throwable e) {
        if (e == null) {
            return Thread.currentThread().isInterrupted();
        }
        if (Thread.currentThread().isInterrupted()) {
            return true;
        }
        if (e instanceof InterruptedIOException) {
            return true;
        }
        if (e instanceof SocketTimeoutException) {
            return false;
        }
        Throwable cause = e.getCause();
        if (cause != null && cause != e) {
            return isCancelled(cause);
        }
        String msg = e.getMessage();
        return msg != null && (
                msg.toLowerCase().contains("cancel")
                        || msg.toLowerCase().contains("abort")
                        || msg.toLowerCase().contains("closed")
        );
    }

    private String login(String baseUrl, String username, String password) throws IOException {
        if (username.isEmpty() || username.codePointCount(0, username.length()) > 64) {
            throw new IOException("Username is required and must not exceed 64 characters");
        }
        URL url = new URL(baseUrl + "/api/auth/login");
        HttpURLConnection conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, AUTH_READ_TIMEOUT_MS);
        trackConnection(conn);
        try {
        conn.setRequestMethod("POST");
        conn.setDoOutput(true);
        conn.setRequestProperty("Content-Type", "application/json");
        conn.setRequestProperty("Accept", "application/json");
        String body = "{\"username\":\"" + escapeJson(username)
                + "\",\"password\":\"" + escapeJson(password) + "\"}";
        try (OutputStream os = conn.getOutputStream()) {
            os.write(body.getBytes(StandardCharsets.UTF_8));
        }
        int code = conn.getResponseCode();
        String contentType = conn.getHeaderField("Content-Type");
        String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());

        // Friendly diagnosis: HTML usually means wrong host/port (e.g., hit Burp UI/proxy page).
        if (looksLikeHtml(resp) || (contentType != null && contentType.toLowerCase().contains("text/html"))) {
            throw new IOException("Login failed: server returned HTML, not API JSON. Check IP/Port and ensure you point to CyberStrikeAI backend.");
        }

        String serverError = SimpleJson.extractStringField(resp, "error");
        if (code < 200 || code >= 300) {
            if (!serverError.isEmpty()) {
                throw new IOException("Login failed (" + code + "): " + serverError);
            }
            throw new IOException("Login failed (" + code + ").");
        }

        if (!serverError.isEmpty()) {
            throw new IOException("Login failed: " + serverError);
        }

        String token = SimpleJson.extractStringField(resp, "token");
        if (token.isEmpty()) {
            throw new IOException("Login response missing token. Check backend address and credentials.");
        }
        return token;
        } finally {
            releaseConnection(conn);
        }
    }

    private void validate(String baseUrl, String token) throws IOException {
        URL url = new URL(baseUrl + "/api/auth/validate");
        HttpURLConnection conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, AUTH_READ_TIMEOUT_MS);
        trackConnection(conn);
        try {
        conn.setRequestMethod("GET");
        conn.setRequestProperty("Authorization", "Bearer " + token);
        int code = conn.getResponseCode();
        String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
        if (code < 200 || code >= 300) {
            throw new IOException("Validate failed (" + code + "): " + resp);
        }
        } finally {
            releaseConnection(conn);
        }
    }

    List<ProjectOption> fetchProjects(Config cfg, String token) throws IOException {
        String resp = authorizedGet(cfg.baseUrl, token, "/api/projects?limit=500");
        List<ProjectOption> out = new ArrayList<>();
        out.add(new ProjectOption("", "(无)"));
        for (String obj : SimpleJson.extractObjectArray(resp, "projects")) {
            String id = SimpleJson.extractStringField(obj, "id");
            if (id.isEmpty()) continue;
            String name = SimpleJson.extractStringField(obj, "name");
            String status = SimpleJson.extractStringField(obj, "status");
            String label = name.isEmpty() ? id : name;
            if ("archived".equalsIgnoreCase(status)) {
                label = label + " [已归档]";
            }
            out.add(new ProjectOption(id, label));
        }
        return out;
    }

    List<RoleOption> fetchRoles(Config cfg, String token) throws IOException {
        String resp = authorizedGet(cfg.baseUrl, token, "/api/roles");
        List<RoleOption> out = new ArrayList<>();
        out.add(new RoleOption("", "默认"));
        for (String obj : SimpleJson.extractObjectArray(resp, "roles")) {
            if (!SimpleJson.extractBooleanField(obj, "enabled", true)) {
                continue;
            }
            String name = SimpleJson.extractStringField(obj, "name");
            if (name.isEmpty()) continue;
            out.add(new RoleOption(name, name));
        }
        return out;
    }

    List<ChannelOption> fetchAIChannels(Config cfg, String token) throws IOException {
        String resp = authorizedGet(cfg.baseUrl, token, "/api/config");
        List<ChannelOption> out = new ArrayList<>();
        out.add(new ChannelOption("", "默认"));
        String aiObj = SimpleJson.extractObjectField(resp, "ai");
        if (aiObj.isEmpty()) return out;
        String defaultChannel = SimpleJson.extractStringField(aiObj, "default_channel");
        String channelsObj = SimpleJson.extractObjectField(aiObj, "channels");
        Map<String, String> channels = SimpleJson.extractObjectMembers(channelsObj);
        List<String> ids = new ArrayList<>(channels.keySet());
        java.util.Collections.sort(ids);
        for (String id : ids) {
            String channelObj = channels.get(id);
            String name = SimpleJson.extractStringField(channelObj, "name");
            String model = SimpleJson.extractStringField(channelObj, "model");
            String label = !name.isEmpty() ? name : (!model.isEmpty() ? model : id);
            if (id.equals(defaultChannel)) {
                label = label + "（默认）";
            }
            out.add(new ChannelOption(id, label));
        }
        return out;
    }

    /** Reads the currently-active exec device plus the selectable list. */
    static final class ExecDeviceList {
        final String active;
        final List<ExecDevice> items;

        ExecDeviceList(String active, List<ExecDevice> items) {
            this.active = active == null || active.isEmpty() ? "auto" : active;
            this.items = items;
        }
    }

    ExecDeviceList fetchExecDevices(Config cfg, String token) throws IOException {
        String resp = authorizedGet(cfg.baseUrl, token, "/api/enhanced/exec/devices");
        String active = SimpleJson.extractStringField(resp, "active");
        List<ExecDevice> out = new ArrayList<>();
        // Synthetic "auto" always first — prefer a node, else VPS.
        out.add(new ExecDevice("auto", "Auto（优先节点，否则 VPS）"));
        for (String obj : SimpleJson.extractObjectArray(resp, "devices")) {
            String id = SimpleJson.extractStringField(obj, "id");
            if (id.isEmpty()) continue;
            String display = SimpleJson.extractStringField(obj, "display_name");
            boolean online = SimpleJson.extractBooleanField(obj, "online", false);
            String egress = SimpleJson.extractStringField(obj, "egress");
            String label = display.isEmpty() ? id : display;
            if (!"vps".equals(id) && !online) {
                label = label + " · 离线";
            }
            if (!egress.isEmpty()) {
                label = label + " · " + egress;
            }
            boolean trusted = SimpleJson.extractBooleanField(obj, "trusted", false);
            boolean eligible = SimpleJson.extractBooleanField(obj, "trust_eligible", false);
            long expires = SimpleJson.extractLongField(obj, "trust_expires_at", 0L);
            out.add(new ExecDevice(id, label, trusted, eligible, expires, online));
        }
        return new ExecDeviceList(active, out);
    }

    /** Sets the global active exec device. {@code device} = "auto" / "vps" / node name. */
    void setExecDevice(Config cfg, String token, String device) throws IOException {
        String d = device == null ? "" : device.trim();
        if (d.isEmpty()) d = "auto";
        String body = "{\"device\":\"" + escapeJson(d) + "\"}";
        authorizedPut(cfg.baseUrl, token, "/api/enhanced/exec/select", body);
    }


    // ---- Trust (per-node full-permission switch; dangerous, HITL only) ----

    /**
     * Turns trust on/off for an execution node. {@code ttlSeconds} only applies to "on".
     * Returns the raw JSON response.
     */
    String setTrust(Config cfg, String token, String device, boolean on, int ttlSeconds, String conversationId) throws IOException {
        String d = device == null ? "" : device.trim();
        if (d.isEmpty() || "vps".equals(d) || "auto".equals(d)) {
            throw new IOException("Trust applies to execution nodes only.");
        }
        StringBuilder b = new StringBuilder("{");
        b.append("\"device\":\"").append(escapeJson(d)).append("\",");
        b.append("\"action\":\"").append(on ? "on" : "off").append("\",");
        b.append("\"ttl_seconds\":").append(on ? Math.max(0, ttlSeconds) : 0).append(",");
        b.append("\"conversation_id\":\"").append(escapeJson(conversationId == null ? "" : conversationId.trim())).append("\"}");
        return authorizedPost(cfg.baseUrl, token, "/api/enhanced/exec/trust", b.toString());
    }

    // ---- Bypass ask (side-channel Q&A about the whole conversation) ----

    static final class BypassTurn {
        final String role;
        final String content;

        BypassTurn(String role, String content) {
            this.role = role == null ? "" : role;
            this.content = content == null ? "" : content;
        }
    }

    static final class BypassResult {
        final String answer;
        final List<BypassTurn> turns;

        BypassResult(String answer, List<BypassTurn> turns) {
            this.answer = answer == null ? "" : answer;
            this.turns = turns;
        }
    }

    private static List<BypassTurn> parseTurns(String resp) {
        List<BypassTurn> turns = new ArrayList<>();
        for (String obj : SimpleJson.extractObjectArray(resp, "turns")) {
            turns.add(new BypassTurn(SimpleJson.extractStringField(obj, "role"),
                    SimpleJson.extractStringField(obj, "content")));
        }
        return turns;
    }

    /** Non-streaming ask; scopeId/blockKind are fixed to "conversation" (plan A). */
    BypassResult askBypass(Config cfg, String token, String channelId, String conversationId,
                           String blockLabel, String blockContent, String question) throws IOException {
        StringBuilder b = new StringBuilder("{");
        b.append("\"channelId\":\"").append(escapeJson(channelId == null ? "" : channelId.trim())).append("\",");
        b.append("\"conversationId\":\"").append(escapeJson(conversationId == null ? "" : conversationId.trim())).append("\",");
        b.append("\"scopeId\":\"conversation\",\"blockKind\":\"conversation\",");
        b.append("\"blockLabel\":\"").append(escapeJson(blockLabel == null ? "" : blockLabel)).append("\",");
        b.append("\"blockContent\":\"").append(escapeJson(blockContent == null ? "" : blockContent)).append("\",");
        b.append("\"question\":\"").append(escapeJson(question == null ? "" : question)).append("\",");
        b.append("\"history\":[]}");
        String resp = authorizedPost(cfg.baseUrl, token, "/api/enhanced/bypass/ask", b.toString());
        return new BypassResult(SimpleJson.extractStringField(resp, "answer"), parseTurns(resp));
    }

    List<BypassTurn> fetchBypassHistory(Config cfg, String token, String conversationId) throws IOException {
        String path = "/api/enhanced/bypass/history?conversationId="
                + java.net.URLEncoder.encode(conversationId == null ? "" : conversationId.trim(), "UTF-8")
                + "&scopeId=conversation";
        return parseTurns(authorizedGet(cfg.baseUrl, token, path));
    }

    void clearBypass(Config cfg, String token, String conversationId) throws IOException {
        String body = "{\"conversationId\":\"" + escapeJson(conversationId == null ? "" : conversationId.trim())
                + "\",\"scopeId\":\"conversation\"}";
        authorizedPost(cfg.baseUrl, token, "/api/enhanced/bypass/clear", body);
    }

    private String authorizedPut(String baseUrl, String token, String path, String body) throws IOException {
        return authorizedWrite("PUT", baseUrl, token, path, body);
    }

    private String authorizedPost(String baseUrl, String token, String path, String body) throws IOException {
        return authorizedWrite("POST", baseUrl, token, path, body);
    }

    private String authorizedWrite(String method, String baseUrl, String token, String path, String body) throws IOException {
        URL url = new URL(baseUrl + path);
        HttpURLConnection conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, AUTH_READ_TIMEOUT_MS);
        try {
            conn.setRequestMethod(method);
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json");
            conn.setRequestProperty("Accept", "application/json");
            conn.setRequestProperty("Authorization", "Bearer " + token);
            try (OutputStream os = conn.getOutputStream()) {
                os.write(body.getBytes(StandardCharsets.UTF_8));
            }
            int code = conn.getResponseCode();
            String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
            if (code < 200 || code >= 300) {
                String serverError = SimpleJson.extractStringField(resp, "error");
                if (!serverError.isEmpty()) {
                    throw new IOException(method + " " + path + " failed (" + code + "): " + serverError);
                }
                throw new IOException(method + " " + path + " failed (" + code + ").");
            }
            return resp;
        } finally {
            conn.disconnect();
        }
    }

    private String authorizedGet(String baseUrl, String token, String path) throws IOException {
        URL url = new URL(baseUrl + path);
        HttpURLConnection conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, AUTH_READ_TIMEOUT_MS);
        try {
            conn.setRequestMethod("GET");
            conn.setRequestProperty("Accept", "application/json");
            conn.setRequestProperty("Authorization", "Bearer " + token);
            int code = conn.getResponseCode();
            String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
            if (code < 200 || code >= 300) {
                throw new IOException("GET " + path + " failed (" + code + "): " + resp);
            }
            return resp;
        } finally {
            conn.disconnect();
        }
    }

    void streamTest(Config cfg, String token, String message, StreamListener listener) {
        streamTest(cfg, token, message, "", "", AgentMode.SINGLE, "", "", "", listener);
    }

    void streamTest(Config cfg, String token, String message, String role, String projectId,
                    AgentMode agentMode, String aiChannelId, String reasoningMode, String reasoningEffort,
                    StreamListener listener) {
        AgentMode mode = agentMode != null ? agentMode : AgentMode.SINGLE;
        String urlStr = cfg.baseUrl + mode.streamPath;

        Map<String, Object> payload = new HashMap<>();
        payload.put("message", message);
        payload.put("conversationId", "");
        payload.put("role", role == null ? "" : role);
        if (projectId != null && !projectId.trim().isEmpty()) {
            payload.put("projectId", projectId.trim());
        }
        if (mode.orchestration != null) {
            payload.put("orchestration", mode.orchestration);
        }
        if (aiChannelId != null && !aiChannelId.trim().isEmpty()) {
            payload.put("aiChannelId", aiChannelId.trim());
        }
        String rMode = reasoningMode == null ? "" : reasoningMode.trim();
        String rEffort = reasoningEffort == null ? "" : reasoningEffort.trim();
        if (!rMode.isEmpty() || !rEffort.isEmpty()) {
            Map<String, String> reasoning = new HashMap<>();
            reasoning.put("mode", rMode);
            reasoning.put("effort", rEffort);
            payload.put("reasoning", reasoning);
        }

        Thread worker = new Thread(() -> {
            HttpURLConnection conn = null;
            try {
                URL url = new URL(urlStr);
                conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, 0);
                trackConnection(conn);
                conn.setRequestMethod("POST");
                conn.setDoOutput(true);
                conn.setRequestProperty("Content-Type", "application/json");
                conn.setRequestProperty("Accept", "text/event-stream");
                conn.setRequestProperty("Authorization", "Bearer " + token);

                String body = toJson(payload);
                try (OutputStream os = conn.getOutputStream()) {
                    os.write(body.getBytes(StandardCharsets.UTF_8));
                }

                int code = conn.getResponseCode();
                InputStream is = (code >= 200 && code < 300) ? conn.getInputStream() : conn.getErrorStream();
                if (is == null) {
                    throw new IOException("No response body (HTTP " + code + ")");
                }

                try (BufferedReader br = new BufferedReader(new InputStreamReader(is, StandardCharsets.UTF_8))) {
                    String line;
                    while ((line = br.readLine()) != null) {
                        if (Thread.currentThread().isInterrupted()) {
                            break;
                        }
                        // SSE format: "data: {json}"
                        if (line.startsWith("data:")) {
                            String json = line.substring("data:".length()).trim();
                            if (!json.isEmpty()) {
                                String type = SimpleJson.extractStringField(json, "type");
                                String msg = SimpleJson.extractStringField(json, "message");
                                listener.onEvent(type, msg, json);
                                if ("done".equals(type)) {
                                    break;
                                }
                            }
                        }
                    }
                }
                if (Thread.currentThread().isInterrupted()) {
                    listener.onError("Cancelled.", null);
                } else {
                    listener.onDone();
                }
            } catch (Exception e) {
                if (isCancelled(e)) {
                    listener.onError("Cancelled.", e);
                } else {
                    listener.onError(e.getMessage(), e);
                }
            } finally {
                if (conn != null) {
                    releaseConnection(conn);
                    conn.disconnect();
                }
            }
        }, "CyberStrikeAI-Stream");
        worker.start();
    }

    void cancelByConversationId(String baseUrl, String token, String conversationId) throws IOException {
        if (conversationId == null || conversationId.trim().isEmpty()) {
            throw new IOException("Missing conversationId.");
        }
        URL url = new URL(baseUrl + "/api/agent-loop/cancel");
        HttpURLConnection conn = SslTrustAll.open(url, AUTH_CONNECT_TIMEOUT_MS, AUTH_READ_TIMEOUT_MS);
        conn.setRequestMethod("POST");
        conn.setDoOutput(true);
        conn.setRequestProperty("Content-Type", "application/json");
        conn.setRequestProperty("Accept", "application/json");
        conn.setRequestProperty("Authorization", "Bearer " + token);

        String body = "{\"conversationId\":\"" + escapeJson(conversationId.trim()) + "\"}";
        try (OutputStream os = conn.getOutputStream()) {
            os.write(body.getBytes(StandardCharsets.UTF_8));
        }

        int code = conn.getResponseCode();
        String resp = readAll(code >= 200 && code < 300 ? conn.getInputStream() : conn.getErrorStream());
        if (code < 200 || code >= 300) {
            String serverError = SimpleJson.extractStringField(resp, "error");
            if (!serverError.isEmpty()) {
                throw new IOException("Cancel failed (" + code + "): " + serverError);
            }
            throw new IOException("Cancel failed (" + code + ").");
        }
    }

    private static String toJson(Map<String, Object> payload) {
        String message = payload.get("message") != null ? String.valueOf(payload.get("message")) : "";
        String conversationId = payload.get("conversationId") != null ? String.valueOf(payload.get("conversationId")) : "";
        String role = payload.get("role") != null ? String.valueOf(payload.get("role")) : "";
        StringBuilder sb = new StringBuilder();
        sb.append("{");
        sb.append("\"message\":\"").append(escapeJson(message)).append("\",");
        sb.append("\"conversationId\":\"").append(escapeJson(conversationId)).append("\",");
        sb.append("\"role\":\"").append(escapeJson(role)).append("\"");
        if (payload.containsKey("projectId") && payload.get("projectId") != null) {
            sb.append(",\"projectId\":\"").append(escapeJson(String.valueOf(payload.get("projectId")))).append("\"");
        }
        if (payload.containsKey("orchestration") && payload.get("orchestration") != null) {
            sb.append(",\"orchestration\":\"").append(escapeJson(String.valueOf(payload.get("orchestration")))).append("\"");
        }
        if (payload.containsKey("aiChannelId") && payload.get("aiChannelId") != null) {
            sb.append(",\"aiChannelId\":\"").append(escapeJson(String.valueOf(payload.get("aiChannelId")))).append("\"");
        }
        Object reasoningObj = payload.get("reasoning");
        if (reasoningObj instanceof Map) {
            @SuppressWarnings("unchecked")
            Map<String, String> reasoning = (Map<String, String>) reasoningObj;
            sb.append(",\"reasoning\":{");
            sb.append("\"mode\":\"").append(escapeJson(reasoning.getOrDefault("mode", ""))).append("\",");
            sb.append("\"effort\":\"").append(escapeJson(reasoning.getOrDefault("effort", ""))).append("\"");
            sb.append("}");
        }
        sb.append("}");
        return sb.toString();
    }

    private static String escapeJson(String s) {
        if (s == null) return "";
        StringBuilder sb = new StringBuilder(s.length() + 16);
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '\\': sb.append("\\\\"); break;
                case '"': sb.append("\\\""); break;
                case '\n': sb.append("\\n"); break;
                case '\r': sb.append("\\r"); break;
                case '\t': sb.append("\\t"); break;
                default:
                    if (c < 0x20) {
                        sb.append(String.format("\\u%04x", (int) c));
                    } else {
                        sb.append(c);
                    }
            }
        }
        return sb.toString();
    }

    private static String readAll(InputStream is) throws IOException {
        if (is == null) return "";
        try (BufferedReader br = new BufferedReader(new InputStreamReader(is, StandardCharsets.UTF_8))) {
            StringBuilder sb = new StringBuilder();
            String line;
            while ((line = br.readLine()) != null) {
                sb.append(line).append('\n');
            }
            return sb.toString().trim();
        }
    }

    private static boolean looksLikeHtml(String s) {
        if (s == null) return false;
        String t = s.trim().toLowerCase();
        return t.startsWith("<!doctype html") || t.startsWith("<html") || t.contains("<head>") || t.contains("<body");
    }
}

