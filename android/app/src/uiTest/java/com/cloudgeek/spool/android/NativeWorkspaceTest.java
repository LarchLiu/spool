package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.FrameLayout;
import androidx.core.widget.NestedScrollView;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.file.Files;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

/** Login/empty workspace boxes and real editable input, with no server or user data. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeWorkspaceTest {
    private void layout(View root, int width) {
        root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, width, 800);
    }

    private JSONObject box(View view, View root) throws Exception {
        int x = 0, y = 0;
        for (View current = view; current != root; current = (View) current.getParent()) {
            x += current.getLeft(); y += current.getTop();
        }
        return new JSONObject().put("x", x).put("y", y)
                .put("width", view.getWidth()).put("height", view.getHeight());
    }

    @Test public void loginAndWelcomeShareAllThreeCatalogsAndNotesWrapWithoutClipping() throws Exception {
        for (String locale : new String[] {"zh-CN", "en", "ja"}) {
            RuntimeEnvironment.setQualifiers("w320dp-h800dp-mdpi");
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, locale);
                NativeLogin login = new NativeLogin(ui, "", true, () -> {}, () -> {});
                controller.get().setContentView(login); layout(login, 320);
                assertEquals(ui.t("Ideas, brought to life."), login.headline.getText().toString());
                assertEquals(ui.t("Sign in to your workspace"), login.heading.getText().toString());
                assertEquals(ui.t("Use the account created by your desktop administrator."), login.description.getText().toString());
                assertEquals(ui.t("Username"), login.usernameLabel.getText().toString());
                assertEquals(ui.t("Password"), login.passwordLabel.getText().toString());
                assertEquals(ui.t("Signing in…"), login.submit.getText().toString());
                assertEquals(ui.t("Need an account? Contact your desktop administrator."), login.help.getText().toString());
                assertFalse(login.submit.isEnabled());
                NativeWelcome welcome = ui.welcome(ui.t("What shall we build today?"),
                        ui.t("Describe your idea. Your agent takes it from here."),
                        "A longer mobile project with reusable native components", ui.t("Run locally. Pick up anytime."));
                welcome.measure(View.MeasureSpec.makeMeasureSpec(284, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.AT_MOST));
                welcome.layout(0, 0, 284, welcome.getMeasuredHeight());
                assertEquals(ui.t("A little space for big ideas"), welcome.eyebrow.getText().toString());
                assertTrue(welcome.notes.getHeight() > 14);
                for (int i = 0; i < welcome.notes.getChildCount(); i++) {
                    View note = welcome.notes.getChildAt(i);
                    assertTrue(note.getLeft() >= 0);
                    assertTrue(note.getRight() <= welcome.notes.getWidth());
                    assertTrue(note.getBottom() <= welcome.notes.getHeight());
                    assertTrue(note.getHeight() >= (i == 0 ? 14 : 13));
                }
            }
        }
    }

    @Test public void editorKeepsCompositionSelectionAndHistoryScrollWhileGrowingAndShrinking() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            LinearLayout page = ui.column();
            NestedScrollView history = new NestedScrollView(controller.get());
            View contents = new View(controller.get());
            contents.setMinimumHeight(3000);
            contents.setLayoutParams(new NestedScrollView.LayoutParams(-1, 3000));
            history.addView(contents); page.addView(history, new LinearLayout.LayoutParams(-1, 0, 1));
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            page.addView(composer); controller.get().setContentView(page); layout(page, 360);
            composer.input.requestFocus();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            layout(page, 360);
            history.scrollTo(0, 900);
            assertEquals(3000, contents.getHeight());
            assertEquals(900, history.getScrollY());
            android.view.inputmethod.InputConnection connection = composer.input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
            assertNotNull(connection);
            assertTrue(connection.setComposingText("日本語\n入力\nThree", 1));
            layout(page, 360);
            assertEquals(99, composer.input.getHeight());
            assertEquals(900, history.getScrollY());
            assertEquals(0, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(composer.input.getText()));
            assertEquals(composer.input.length(), composer.input.getSelectionEnd());
            connection.finishComposingText();
            assertEquals(-1, android.view.inputmethod.BaseInputConnection.getComposingSpanStart(composer.input.getText()));
            composer.input.setText("One\nTwo\nThree\nFour\nFive\nSix\nSeven\nEight"); layout(page, 360);
            assertEquals(176, composer.input.getHeight());
            composer.input.setSelection(composer.input.length());
            assertEquals(900, history.getScrollY());
            composer.input.setText(""); layout(page, 360);
            assertEquals(48, composer.input.getHeight());
            assertEquals(900, history.getScrollY());
            assertEquals(6, composer.input.getMaxLines());
        }
    }

    @Test @Config(sdk = 26) public void loginAndAutosizingInputAlsoWorkOnTheMinimumAndroidVersion() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "ja");
            NativeLogin login = new NativeLogin(ui, "", false, () -> {}, () -> {});
            controller.get().setContentView(login); layout(login, 360);
            assertEquals(ui.t("Username"), login.username.getContentDescription());
            Bitmap image = Bitmap.createBitmap(360, 800, Bitmap.Config.ARGB_8888);
            login.draw(new Canvas(image));
            assertEquals(255, android.graphics.Color.alpha(image.getPixel(0, 0)));
            image.recycle();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            composer.input.setText("One\nTwo\nThree");
            controller.get().setContentView(composer);
            composer.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.AT_MOST));
            composer.layout(0, 0, 360, composer.getMeasuredHeight());
            assertEquals(99, composer.input.getHeight());
            assertEquals(6, composer.input.getMaxLines());
        }
    }
}
