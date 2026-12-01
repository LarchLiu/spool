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
public class NativeTaskRepositoryTest {
  private TextView text(View root, String value) {
    if (root instanceof TextView && value.equals(((TextView) root).getText().toString())) return (TextView) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        TextView found = text(((ViewGroup) root).getChildAt(i), value);
        if (found != null) return found;
      }
    return null;
  }

  private void choose(NativeUi ui, NativeSelect select, String label) {
    select.open(false);
    ((View) text(ui.activePopover.content, label).getParent()).performClick();
  }

  private View description(View root, String value) {
    if (value.equals(String.valueOf(root.getContentDescription()))) return root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        View found = description(((ViewGroup) root).getChildAt(i), value);
        if (found != null) return found;
      }
    return null;
  }

  @Test
  public void repositoryDefaultsAndRemoteChangesUseDiscoveredRefs() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      List<String> requests = new ArrayList<>();
      NativeTaskRepository form = new NativeTaskRepository(ui, new JSONObject(), "/api/projects/project", (path, done) -> {
        requests.add(path);
        try {
          boolean mirror = path.endsWith("remote=mirror");
          done.done(new JSONObject().put("repository", true)
              .put("remotes", new JSONArray(List.of("team", "mirror")))
              .put("branches", new JSONArray(List.of("refs/heads/work", "refs/heads/release")))
              .put("remote_branches", new JSONArray(List.of(mirror ? "refs/heads/mirror-release" : "refs/heads/integration")))
              .put("defaults", new JSONObject().put("remote", mirror ? "mirror" : "team")
                  .put("upstream", "refs/heads/integration").put("target", "refs/heads/work")), null);
        } catch (Exception error) { done.done(null, error); }
      });
      controller.get().setContentView(form);
      form.load();
      assertEquals("team", form.remote.value());
      assertEquals("refs/heads/integration", form.upstream.value());
      assertEquals("refs/heads/work", form.target.value());
      assertEquals(2, form.branches().length());
      form.measure(View.MeasureSpec.makeMeasureSpec(500, View.MeasureSpec.EXACTLY),
          View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
      form.layout(0, 0, 500, 800);
      choose(ui, form.remote, "mirror");
      assertEquals("/api/projects/project/task-repository?remote=mirror", requests.get(1));
      assertEquals("", form.upstream.value());
      choose(ui, form.upstream, "mirror-release");
      assertEquals("refs/heads/mirror-release", form.upstream.value());
      choose(ui, form.target, "release");
      assertEquals("refs/heads/release", form.target.value());
    }
  }

  @Test
  public void branchPermissionsCanSelectSeveralRefsAndRetainMissingGrants() throws Exception {
    try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
      NativeUi ui = new NativeUi(controller.get(), false, "en");
      NativeTaskBranches form = new NativeTaskBranches(ui, new JSONArray(List.of("refs/heads/dev", "refs/heads/release")),
          new JSONArray(List.of("refs/heads/old")));
      controller.get().setContentView(form);
      assertNotNull(text(form, "old (Unavailable)"));
      assertEquals("refs/heads/old", form.values().getString(0));
      form.measure(View.MeasureSpec.makeMeasureSpec(500, View.MeasureSpec.EXACTLY),
          View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
      form.layout(0, 0, 500, 800);
      NativeSelect add = (NativeSelect) description(form, "Allowed merge branches");
      choose(ui, add, "dev");
      choose(ui, add, "release");
      assertEquals(3, form.values().length());
      assertFalse(add.isEnabled());
      description(form, "Remove · dev").performClick();
      assertTrue(add.isEnabled());
      assertEquals("refs/heads/release", form.values().getString(1));
      form.options(new JSONArray());
      assertEquals(2, form.values().length());
      assertNotNull(text(form, "release (Unavailable)"));
    }
  }
}
