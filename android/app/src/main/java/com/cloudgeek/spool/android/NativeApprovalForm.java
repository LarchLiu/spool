package com.cloudgeek.spool.android;

import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.text.method.PasswordTransformationMethod;
import android.view.View;
import android.widget.EditText;
import android.widget.LinearLayout;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Supplier;

/** Primitive MCP elicitation inputs. The server validates submitted values. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeApprovalForm extends LinearLayout {
    private final Map<String, Supplier<Object>> values = new LinkedHashMap<>();
    private final List<View> controls = new ArrayList<>();
    private EditText jsonForm, feedback;
    private final NativeDomainPresentation chrome;
    private final NativeUi ui;

    NativeApprovalForm(NativeUi parent, JSONObject request) {
        this(parent, request.optJSONArray("fields") == null ? new JSONArray() : request.optJSONArray("fields"));
        NativeUi ui = this.ui;
        if (request.optBoolean("json_form")) {
            addView(NativeDomainPresentation.find(ui).label(ui.t("Form values (JSON)"), "text.label"));
            addSchemaPreview(ui, request.optJSONObject("schema"));
            jsonForm = multiline(ui, ui.t("Form values (JSON)"));
            jsonForm.setContentDescription(ui.t("Form values (JSON)"));
            jsonForm.setText(schemaDefaults(request.optJSONObject("schema"), 0).toString());
            jsonForm.setMinLines(5); controls.add(jsonForm); addView(jsonForm);
        }
        if (request.optBoolean("feedback")) {
            addView(NativeDomainPresentation.find(ui).label(ui.t("Feedback for denial (optional)"), "text.label"));
            feedback = multiline(ui, ui.t("Feedback for denial (optional)"));
            feedback.setFilters(new android.text.InputFilter[] {new android.text.InputFilter.LengthFilter(4096)});
            controls.add(feedback); addView(feedback);
        }
    }

    private void addSchemaPreview(NativeUi ui, JSONObject schema) {
        android.widget.TextView value = NativeDomainPresentation.find(ui).label(schema == null ? "{}" : schema.toString(), "text.code");
        value.setTypeface(android.graphics.Typeface.MONOSPACE); value.setTextIsSelectable(true);
        value.setVisibility(GONE);
        android.widget.Button toggle = NativeDomainPresentation.find(ui).quiet(ui.t("Requested form schema"), () -> value.setVisibility(value.getVisibility() == GONE ? VISIBLE : GONE));
        controls.add(toggle); addView(toggle); addView(value);
    }

    private static EditText multiline(NativeUi ui, String label) {
        EditText input = NativeDomainPresentation.find(ui).field(label, false);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        input.setSingleLine(false); input.setGravity(android.view.Gravity.TOP | android.view.Gravity.START);
        return input;
    }

    private static Object schemaDefaults(JSONObject schema, int depth) {
        if (schema == null || depth > 12) return JSONObject.NULL;
        if (schema.has("default")) return schema.opt("default");
        if (schema.has("const")) return schema.opt("const");
        JSONArray options = schema.optJSONArray("enum");
        if (options != null && options.length() > 0) return options.opt(0);
        JSONObject properties = schema.optJSONObject("properties");
        if (properties != null || schema.optString("type").equals("object")) {
            JSONObject result = new JSONObject();
            if (properties != null) { java.util.Iterator<String> names = properties.keys(); while (names.hasNext()) { String name = names.next(); try { result.put(name, schemaDefaults(properties.optJSONObject(name), depth + 1)); } catch (org.json.JSONException invalid) { throw new IllegalArgumentException(invalid); } } }
            return result;
        }
        switch (schema.optString("type")) {
            case "array": return new JSONArray();
            case "boolean": return false;
            case "integer": case "number": return schema.optDouble("minimum", 0);
            default: return "";
        }
    }

    NativeApprovalForm(NativeUi parent, JSONArray fields) {
        super(parent.context);
        chrome = new NativeDomainPresentation(parent, this);
        NativeUi ui = chrome.ui; this.ui = ui;
        setOrientation(VERTICAL);
        for (int i = 0; i < fields.length(); i++) {
            JSONObject field = fields.optJSONObject(i);
            if (field == null) continue;
            String name = field.optString("name"), type = field.optString("type"), label = field.optString("label", name);
            addView(NativeDomainPresentation.find(ui).label(ui.t(label) + (field.optBoolean("required") && !type.equals("boolean") ? " *" : ""), "text.label"));
            if (!field.optString("description").isEmpty()) addView(NativeDomainPresentation.find(ui).label(ui.t(field.optString("description")), "text.secondary"));
            JSONArray options = field.optJSONArray("options");
            if (type.equals("boolean")) {
                NativeCheckbox input = checkbox(ui);
                input.setChecked(field.optBoolean("default"));
                input.setContentDescription(ui.t(label));
                controls.add(input); addView(input);
                values.put(name, input::isChecked);
            } else if (type.equals("array")) {
                if (options == null) options = new JSONArray();
                List<NativeCheckbox> inputs = new ArrayList<>();
                JSONArray defaults = field.optJSONArray("default");
                for (int j = 0; j < options.length(); j++) {
                    JSONObject option = options.optJSONObject(j);
                    if (option == null) continue;
                    String value = option.optString("value");
                    NativeCheckbox input = checkbox(ui);
                    input.setTag(value); input.setText(ui.t(option.optString("label", value)));
                    if (defaults != null) for (int k = 0; k < defaults.length(); k++) if (value.equals(defaults.optString(k))) input.setChecked(true);
                    inputs.add(input); controls.add(input); addView(input);
                    if (!option.optString("description").isEmpty()) addView(NativeDomainPresentation.find(ui).label(option.optString("description"), "text.secondary"));
                }
                EditText other = field.optBoolean("allow_other") ? NativeDomainPresentation.find(ui).field(ui.t("Other answer"), false) : null;
                if (other != null) { controls.add(other); addView(other); }
                values.put(name, () -> {
                    JSONArray result = new JSONArray();
                    for (NativeCheckbox input : inputs) if (input.isChecked()) result.put(input.getTag());
                    if (other != null && other.length() > 0) result.put(other.getText().toString());
                    return result;
                });
            } else if (options != null && options.length() > 0) {
                String[] ids = new String[options.length() + 1], labels = new String[ids.length], descriptions = new String[ids.length];
                ids[0] = ""; labels[0] = "—";
                for (int j = 0; j < options.length(); j++) {
                    JSONObject option = options.optJSONObject(j);
                    ids[j + 1] = option.optString("value"); labels[j + 1] = ui.t(option.optString("label", ids[j + 1])); descriptions[j+1] = option.optString("description");
                }
                String[] selected = {field.isNull("default") ? "" : field.optString("default")};
                EditText other = field.optBoolean("allow_other") ? NativeDomainPresentation.find(ui).field(ui.t("Other answer"), false) : null;
                NativeSelect[] select = new NativeSelect[1];
                select[0] = new NativeSelect(ui, label, selected[0], ids, labels, descriptions, false, value -> {
                    selected[0] = value; select[0].bind(value);
                    if (other != null) other.setText("");
                });
                controls.add(select[0]); addView(select[0]);
                if (other != null) { controls.add(other); addView(other); other.setContentDescription(label + ": " + ui.t("Other answer")); }
                values.put(name, () -> other != null && other.length() > 0 ? other.getText().toString() : selected[0].isEmpty() ? null : selected[0]);
            } else {
                boolean multipleLines = field.optBoolean("multiline") || type.equals("json");
                EditText input = multipleLines ? multiline(ui, label) : NativeDomainPresentation.find(ui).field(label, false);
                input.setContentDescription(label);
                if (!field.isNull("default")) input.setText(field.optString("default"));
                boolean numeric = type.equals("integer") || type.equals("number");
                if (multipleLines) input.setMinLines(3);
                if (type.equals("json")) chrome.textTypeface(input, "monospace");
                if (field.optBoolean("secret")) {
                    input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD
                            | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS | (multipleLines ? InputType.TYPE_TEXT_FLAG_MULTI_LINE : 0));
                    // setInputType/setSingleLine 会重置遮罩和换行行为。
                    // 最后仅设置显示遮罩，不改变实际输入值。
                    input.setSingleLine(!multipleLines);
                    input.setTransformationMethod(PasswordTransformationMethod.getInstance());
                }
                if (numeric) input.setInputType(InputType.TYPE_CLASS_NUMBER | InputType.TYPE_NUMBER_FLAG_SIGNED
                        | (type.equals("number") ? InputType.TYPE_NUMBER_FLAG_DECIMAL : 0));
                controls.add(input); addView(input);
                if (field.optBoolean("secret") && multipleLines) addSecretToggle(ui, input, label);
                // 字段存在性与字符串长度独立：未触碰的可选字段省略，
                // 提供默认值或编辑（包括清空）表示显式提供值；必填字段
                // 始终提供字段名，非空要求由 min_length 明确指定。
                boolean[] provided = {field.optBoolean("required") || !field.isNull("default")};
                input.addTextChangedListener(new TextWatcher() {
                    @Override public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
                    @Override public void onTextChanged(CharSequence value, int start, int before, int count) { provided[0] = true; }
                    @Override public void afterTextChanged(Editable value) {}
                });
                values.put(name, () -> {
                    String value = input.getText().toString();
                    if (numeric || type.equals("json")) {
                        if (value.isEmpty() && !field.optBoolean("required")) return null;
                    } else if (!provided[0]) return null;
                    if (type.equals("json")) try { return new JSONObject(value); } catch (org.json.JSONException invalid) { input.setError(label); throw new IllegalArgumentException(invalid); }
                    if (!numeric) {
                        int length = value.codePointCount(0, value.length());
                        if ((!field.isNull("min_length") && length < field.optInt("min_length"))
                                || (!field.isNull("max_length") && length > field.optInt("max_length"))) {
                            input.setError(label); throw new IllegalArgumentException(label);
                        }
                        input.setError(null); return value;
                    }
                    try { return Double.valueOf(value); }
                    catch (NumberFormatException invalid) { input.setError(label); throw invalid; }
                });
            }
            addView(NativeDomainPresentation.find(ui).gap(10));
        }
    }

    private void addSecretToggle(NativeUi ui, EditText input, String label) {
        android.widget.Button toggle = NativeDomainPresentation.find(ui).quiet(ui.t("Show secret"), () -> {});
        toggle.setContentDescription(label + ": " + ui.t("Show secret"));
        toggle.setOnClickListener(view -> {
            int start = input.getSelectionStart(), end = input.getSelectionEnd();
            boolean show = input.getTransformationMethod() != null;
            input.setTransformationMethod(show ? null : PasswordTransformationMethod.getInstance());
            if (start >= 0 && end >= 0) input.setSelection(start, end);
            String title = show ? ui.t("Hide secret") : ui.t("Show secret");
            toggle.setText(title); toggle.setContentDescription(label + ": " + title);
            toggle.setSelected(show);
        });
        controls.add(toggle); addView(toggle);
    }

    private static NativeCheckbox checkbox(NativeUi ui) {
        NativeCheckbox input = new NativeCheckbox(ui);
        NativeDomainPresentation.bindText(ui, input, "text.ui"); input.setMinHeight(ui.dp(48));
        return input;
    }

    JSONObject content() {
        if (jsonForm != null) try { return new JSONObject(jsonForm.getText().toString()); }
        catch (org.json.JSONException invalid) { jsonForm.setError("JSON"); throw new IllegalArgumentException(invalid); }
        JSONObject result = new JSONObject();
        for (Map.Entry<String, Supplier<Object>> entry : values.entrySet()) {
            Object value = entry.getValue().get();
            if (value != null) try { result.put(entry.getKey(), value); }
            catch (org.json.JSONException invalid) { throw new IllegalArgumentException(invalid); }
        }
        return result;
    }

    String feedback() { return feedback == null ? "" : feedback.getText().toString(); }

    @Override public void setEnabled(boolean enabled) {
        super.setEnabled(enabled);
        for (View control : controls) control.setEnabled(enabled);
    }
}
