package burp;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * Minimal JSON extractor for the SSE payloads we emit:
 * {"type":"...","message":"...","data":...}
 *
 * This is NOT a general-purpose JSON parser; it's intentionally small to avoid external deps.
 */
final class SimpleJson {
    private SimpleJson() {}

    static Map<String, String> extractTopLevelStringFields(String json, String... keys) {
        Map<String, String> out = new HashMap<>();
        if (json == null) return out;
        for (String key : keys) {
            out.put(key, extractStringField(json, key));
        }
        return out;
    }

    static String extractStringField(String json, String key) {
        if (json == null || key == null) return "";
        String needle = "\"" + key + "\"";
        int k = json.indexOf(needle);
        if (k < 0) return "";
        int colon = json.indexOf(':', k + needle.length());
        if (colon < 0) return "";
        int i = colon + 1;
        while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
        if (i >= json.length() || json.charAt(i) != '"') return "";
        i++; // after opening quote
        StringBuilder sb = new StringBuilder();
        boolean esc = false;
        while (i < json.length()) {
            char c = json.charAt(i++);
            if (esc) {
                switch (c) {
                    case '"': sb.append('"'); break;
                    case '\\': sb.append('\\'); break;
                    case '/': sb.append('/'); break;
                    case 'b': sb.append('\b'); break;
                    case 'f': sb.append('\f'); break;
                    case 'n': sb.append('\n'); break;
                    case 'r': sb.append('\r'); break;
                    case 't': sb.append('\t'); break;
                    case 'u':
                        if (i + 3 < json.length()) {
                            String hex = json.substring(i, i + 4);
                            try {
                                sb.append((char) Integer.parseInt(hex, 16));
                                i += 4;
                            } catch (NumberFormatException ignored) {
                                // best-effort: keep raw
                                sb.append("\\u").append(hex);
                                i += 4;
                            }
                        }
                        break;
                    default:
                        sb.append(c);
                }
                esc = false;
                continue;
            }
            if (c == '\\') {
                esc = true;
                continue;
            }
            if (c == '"') {
                break;
            }
            sb.append(c);
        }
        return sb.toString();
    }

    static boolean extractBooleanField(String json, String key, boolean defaultValue) {
        if (json == null || key == null) return defaultValue;
        String needle = "\"" + key + "\"";
        int k = json.indexOf(needle);
        if (k < 0) return defaultValue;
        int colon = json.indexOf(':', k + needle.length());
        if (colon < 0) return defaultValue;
        int i = colon + 1;
        while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
        if (i >= json.length()) return defaultValue;
        if (json.startsWith("true", i)) return true;
        if (json.startsWith("false", i)) return false;
        return defaultValue;
    }

    static long extractLongField(String json, String key, long defaultValue) {
        if (json == null || key == null) return defaultValue;
        String needle = "\"" + key + "\"";
        int k = json.indexOf(needle);
        if (k < 0) return defaultValue;
        int colon = json.indexOf(':', k + needle.length());
        if (colon < 0) return defaultValue;
        int i = colon + 1;
        while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
        int j = i;
        while (j < json.length() && (Character.isDigit(json.charAt(j)) || (j == i && json.charAt(j) == '-'))) j++;
        if (j == i) return defaultValue;
        try {
            return Long.parseLong(json.substring(i, j));
        } catch (NumberFormatException e) {
            return defaultValue;
        }
    }

    /** Extracts the raw JSON of a nested object field, e.g. the "ai" object inside GET /api/config. Empty if absent or not an object. */
    static String extractObjectField(String json, String key) {
        if (json == null || key == null) return "";
        String needle = "\"" + key + "\"";
        int k = json.indexOf(needle);
        if (k < 0) return "";
        int colon = json.indexOf(':', k + needle.length());
        if (colon < 0) return "";
        int i = colon + 1;
        while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
        if (i >= json.length() || json.charAt(i) != '{') return "";
        return extractBalancedObject(json, i);
    }

    /** Extracts the top-level members of a JSON object (e.g. ai.channels) as key -> raw value JSON (object/string/etc, unparsed). */
    static Map<String, String> extractObjectMembers(String objectJson) {
        Map<String, String> out = new HashMap<>();
        if (objectJson == null) return out;
        int open = objectJson.indexOf('{');
        if (open < 0) return out;
        int i = open + 1;
        int n = objectJson.length();
        while (i < n) {
            while (i < n && Character.isWhitespace(objectJson.charAt(i))) i++;
            if (i >= n || objectJson.charAt(i) == '}') break;
            if (objectJson.charAt(i) == ',') { i++; continue; }
            if (objectJson.charAt(i) != '"') { i++; continue; }
            // read key
            int keyStart = i + 1;
            int j = keyStart;
            StringBuilder key = new StringBuilder();
            boolean esc = false;
            while (j < n) {
                char c = objectJson.charAt(j);
                if (esc) { key.append(c); esc = false; j++; continue; }
                if (c == '\\') { esc = true; j++; continue; }
                if (c == '"') { j++; break; }
                key.append(c);
                j++;
            }
            int colon = objectJson.indexOf(':', j);
            if (colon < 0) break;
            int v = colon + 1;
            while (v < n && Character.isWhitespace(objectJson.charAt(v))) v++;
            if (v >= n) break;
            String value;
            char vc = objectJson.charAt(v);
            if (vc == '{') {
                value = extractBalancedObject(objectJson, v);
                i = v + value.length();
            } else if (vc == '"') {
                int vs = v + 1;
                int ve = vs;
                boolean esc2 = false;
                while (ve < n) {
                    char c = objectJson.charAt(ve);
                    if (esc2) { esc2 = false; ve++; continue; }
                    if (c == '\\') { esc2 = true; ve++; continue; }
                    if (c == '"') break;
                    ve++;
                }
                value = objectJson.substring(v, Math.min(ve + 1, n));
                i = v + value.length();
            } else {
                int ve = v;
                while (ve < n && objectJson.charAt(ve) != ',' && objectJson.charAt(ve) != '}') ve++;
                value = objectJson.substring(v, ve);
                i = ve;
            }
            out.put(key.toString(), value);
        }
        return out;
    }

    private static String extractBalancedObject(String json, int braceStart) {
        int depth = 0;
        boolean inStr = false;
        boolean esc = false;
        for (int i = braceStart; i < json.length(); i++) {
            char ch = json.charAt(i);
            if (inStr) {
                if (esc) esc = false;
                else if (ch == '\\') esc = true;
                else if (ch == '"') inStr = false;
                continue;
            }
            if (ch == '"') inStr = true;
            else if (ch == '{') depth++;
            else if (ch == '}') {
                depth--;
                if (depth == 0) {
                    return json.substring(braceStart, i + 1);
                }
            }
        }
        return "";
    }

    /** Extracts each top-level object inside a JSON array field, e.g. projects / roles. */
    static List<String> extractObjectArray(String json, String arrayKey) {
        List<String> out = new ArrayList<>();
        if (json == null || arrayKey == null) return out;
        String needle = "\"" + arrayKey + "\"";
        int k = json.indexOf(needle);
        if (k < 0) return out;
        int bracket = json.indexOf('[', k);
        if (bracket < 0) return out;
        int i = bracket + 1;
        while (i < json.length()) {
            while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
            if (i >= json.length()) break;
            char c = json.charAt(i);
            if (c == ']') break;
            if (c == ',') {
                i++;
                continue;
            }
            if (c != '{') {
                i++;
                continue;
            }
            int start = i;
            int depth = 0;
            boolean inStr = false;
            boolean esc = false;
            for (; i < json.length(); i++) {
                char ch = json.charAt(i);
                if (inStr) {
                    if (esc) esc = false;
                    else if (ch == '\\') esc = true;
                    else if (ch == '"') inStr = false;
                    continue;
                }
                if (ch == '"') inStr = true;
                else if (ch == '{') depth++;
                else if (ch == '}') {
                    depth--;
                    if (depth == 0) {
                        out.add(json.substring(start, i + 1));
                        i++;
                        break;
                    }
                }
            }
        }
        return out;
    }
}

