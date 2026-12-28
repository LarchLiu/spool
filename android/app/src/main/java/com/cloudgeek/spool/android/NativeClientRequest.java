package com.cloudgeek.spool.android;

import java.io.IOException;
import org.json.JSONObject;
import org.json.JSONTokener;
import spoolnet.Client;

/** 不依赖界面的原生请求与响应解析，供已授权的后台会话复用。 */
final class NativeClientRequest {
    private NativeClientRequest() {}

    static Object request(Client client, String path, JSONObject body, String csrf, String locale) throws Exception {
        if (client == null)
            throw new IOException(NativeText.translate("Configure a server in Settings first.", locale));
        return decode(client.request(body == null ? "GET" : "POST", "/api" + path,
                body == null ? "" : body.toString(), csrf, locale), locale);
    }

    static Object decode(String raw, String locale) throws Exception {
        JSONObject envelope = new JSONObject(raw);
        int status = envelope.optInt("status");
        Object value;
        try {
            value = new JSONTokener(envelope.optString("body")).nextValue();
        } catch (Exception error) {
            throw new MainActivity.ApiFailure(status,
                    NativeText.translate("The server returned an invalid response", locale));
        }
        if (status < 200 || status >= 300) {
            JSONObject error = value instanceof JSONObject ? (JSONObject) value : new JSONObject();
            throw new MainActivity.ApiFailure(status, error.optString("error", "HTTP " + status),
                    error.optString("code"), error);
        }
        return value;
    }
}
