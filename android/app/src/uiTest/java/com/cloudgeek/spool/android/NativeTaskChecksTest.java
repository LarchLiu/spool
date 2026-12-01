package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.view.*;
import android.widget.*;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeTaskChecksTest {
  private TextView text(View root, String value) {
    if (root instanceof TextView && value.equals(((TextView) root).getText().toString()))
      return (TextView) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        TextView found = text(((ViewGroup) root).getChildAt(i), value);
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void editingAndRemovingChecksKeepsEachCommandTogether() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray saved = new JSONArray().put(new JSONObject().put("id", "test")
          .put("args", new JSONArray().put("bun").put("test")).put("required", false));
      NativeTaskChecks form = new NativeTaskChecks(ui, saved);
      controller.get().setContentView(form);
      assertEquals("test", form.values().getJSONObject(0).getString("id"));
      assertFalse(form.values().getJSONObject(0).getBoolean("required"));
      ((EditText) text(form, "bun\ntest")).setText("bun\nrun\ncheck");
      text(form, "Add check").performClick();
      assertEquals(2, form.values().length());
      assertTrue(form.values().getJSONObject(1).getBoolean("required"));
      assertEquals("check", form.values().getJSONObject(0).getJSONArray("args").getString(2));
      text(form, "Remove").performClick();
      assertEquals(1, form.values().length());
      assertEquals("", form.values().getJSONObject(0).getString("id"));
      text(form, "Remove").performClick();
      assertEquals(0, form.values().length());
      assertEquals(View.VISIBLE, text(form, "No validation checks configured.").getVisibility());
      assertNotNull(text(form, "Add check"));
    }
  }
}
