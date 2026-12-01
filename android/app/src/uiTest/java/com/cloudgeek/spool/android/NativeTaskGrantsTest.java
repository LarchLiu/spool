package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.view.*;
import android.widget.*;
import java.util.*;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeTaskGrantsTest {
  private List<NativeSelect> selectors(View root) {
    List<NativeSelect> result = new ArrayList<>();
    if (root instanceof NativeSelect) result.add((NativeSelect) root);
    else if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++)
        result.addAll(selectors(((ViewGroup) root).getChildAt(i)));
    return result;
  }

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

  private NativeSwitch toggle(View root, String label) {
    if (root instanceof NativeSwitch && label.contentEquals(root.getContentDescription()))
      return (NativeSwitch) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        NativeSwitch found = toggle(((ViewGroup) root).getChildAt(i), label);
        if (found != null) return found;
      }
    return null;
  }

  private View action(View root, String label) {
    if (root.getContentDescription() != null && label.contentEquals(root.getContentDescription())) return root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        View found = action(((ViewGroup) root).getChildAt(i), label);
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void selectsNamedMembersAndPreservesPermissionIDs() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray members = new JSONArray()
          .put(new JSONObject().put("id", "opaque-one").put("nickname", "Reviewer").put("username", "alice"))
          .put(new JSONObject().put("id", "opaque-two").put("nickname", "Reviewer").put("username", "bob"));
      JSONArray saved = new JSONArray().put(new JSONObject().put("user_id", "opaque-one")
          .put("edit", true).put("review", true).put("branches", new JSONArray().put("refs/heads/main")));
      NativeTaskGrants form = new NativeTaskGrants(ui, members, saved, new JSONArray().put("refs/heads/main"));
      ScrollView viewport = new ScrollView(ui.context);
      viewport.addView(form);
      controller.get().setContentView(viewport);
      assertNotNull(text(form, "Reviewer (alice)"));
      JSONObject restored = form.values().getJSONObject(0);
      assertEquals("opaque-one", restored.getString("user_id"));
      assertTrue(restored.getBoolean("edit"));
      assertTrue(restored.getBoolean("review"));
      assertEquals("refs/heads/main", restored.getJSONArray("branches").getString(0));
      assertTrue(toggle(form, "Planning edit").isChecked());
      assertTrue(toggle(form, "Review").isChecked());
      toggle(form, "Planning edit").performClick();
      toggle(form, "Review").performClick();
      assertFalse(form.values().getJSONObject(0).getBoolean("edit"));
      assertFalse(form.values().getJSONObject(0).getBoolean("review"));
      text(form, "Planning edit").performClick();
      text(form, "Review").performClick();
      assertTrue(form.values().getJSONObject(0).getBoolean("edit"));
      assertTrue(form.values().getJSONObject(0).getBoolean("review"));
      text(form, "Add member permission").performClick();
      try {
        form.values();
        fail("an unselected permission must not be saved");
      } catch (IllegalArgumentException expected) {
        assertEquals("Select a person", expected.getMessage());
      }
      List<NativeSelect> choices = selectors(form).stream().filter(select -> "Member".contentEquals(select.getContentDescription())).toList();
      viewport.measure(View.MeasureSpec.makeMeasureSpec(500, View.MeasureSpec.EXACTLY),
          View.MeasureSpec.makeMeasureSpec(400, View.MeasureSpec.EXACTLY));
      viewport.layout(0, 0, 500, 400);
      assertTrue("the member selector should fit its name instead of filling the card",
          choices.get(0).getWidth() < form.getWidth() / 2);
      choices.get(1).requestRectangleOnScreen(new android.graphics.Rect(0, 0,
          choices.get(1).getWidth(), choices.get(1).getHeight()), true);
      choices.get(1).open(false);
      assertNull(text(ui.activePopover.content, "Reviewer (alice)"));
      ((View) text(ui.activePopover.content, "Reviewer (bob)").getParent()).performClick();
      assertNotNull(text(form, "Reviewer (bob)"));
      assertEquals("opaque-two", form.values().getJSONObject(1).getString("user_id"));
      assertEquals("opaque-one", form.values().getJSONObject(0).getString("user_id"));
      assertFalse(text(form, "Add member permission").isEnabled());
      action(form, "Remove").performClick();
      assertTrue(text(form, "Add member permission").isEnabled());
      assertEquals("opaque-two", form.values().getJSONObject(0).getString("user_id"));
    }
  }

  @Test
  public void uniqueMemberNamesDoNotShowTheirAccountOrID() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      JSONArray members = new JSONArray().put(new JSONObject().put("id", "opaque-member")
          .put("nickname", "Reviewer").put("username", "login-account"));
      NativeTaskGrants form = new NativeTaskGrants(ui, members, new JSONArray().put(
          new JSONObject().put("user_id", "opaque-member")), new JSONArray());
      assertNotNull(text(form, "Reviewer"));
      assertNull(text(form, "Reviewer (login-account)"));
      assertNull(text(form, "opaque-member"));
      assertEquals("opaque-member", form.values().getJSONObject(0).getString("user_id"));
    }
  }

  @Test
  public void missingMembersArePreservedAndEmptyDirectoriesCannotAddPermissions() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "zh-CN");
      JSONArray saved = new JSONArray().put(new JSONObject().put("user_id", "removed-member")
          .put("edit", false).put("review", true).put("branches", new JSONArray()));
      NativeTaskGrants form = new NativeTaskGrants(ui, new JSONArray(), saved, new JSONArray());
      assertNotNull(text(form, "不可用"));
      assertEquals("removed-member", form.values().getJSONObject(0).getString("user_id"));
      assertFalse(text(form, "添加成员权限").isEnabled());
      assertNotNull(text(form, "成员"));
    }
  }
}
