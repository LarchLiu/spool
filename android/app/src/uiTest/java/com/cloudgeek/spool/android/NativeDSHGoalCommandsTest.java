package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26,35})
public class NativeDSHGoalCommandsTest {
    private JSONObject definition() throws Exception {
        return new JSONObject().put("name","native-goal").put("displayName","Goal").put("kind","control")
                .put("scope","native").put("builtin",true).put("argumentPolicy","goal_control")
                .put("argumentHint","[clear|pause]").put("executionMode","operation")
                .put("description","Set or view the goal for a long-running task");
    }

    @Test public void nativeGoalUsesVerifiedPolicyAndGoalIcon() throws Exception {
        NativeSlashCommand command = NativeSlashCommand.catalog(new JSONArray().put(definition()),true).get(0);
        assertTrue(command.operation()); assertEquals("goal",command.icon());
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(),false,"en");
            assertEquals("Goal",command.title(ui)); assertEquals("/native-goal [clear|pause]",command.usage(ui));
        }
        for (String line : new String[]{"/native-goal","/native-goal clear","/native-goal PaUsE","/native-goal\tpause"})
            assertEquals(line,"",command.validateNativeControl(line,NativeSlashCommand.parse(line)));
        for (String line : new String[]{"/native-goal objective","/native-goal resume","/native-goal edit objective",
                "/native-goal stop","/native-goal off","/native-goal\npause","/native-goal clear extra"})
            assertTrue(line,command.validateNativeControl(line,NativeSlashCommand.parse(line)).contains("currently supports"));
    }

    @Test public void goalRequiresOperationAndKeepsNativeToken() throws Exception {
        JSONObject missingMode=definition();missingMode.remove("executionMode");
        NativeSlashCommand command=NativeSlashCommand.catalog(new JSONArray().put(missingMode),true).get(0);
        assertEquals("This command's execution mode is unsupported.",command.validateNativeControl("/native-goal",NativeSlashCommand.parse("/native-goal")));
        java.util.List<NativeSlashCommand> commands=NativeSlashCommand.catalog(new JSONArray().put(definition()),true);
        assertNull(NativeSlashCommand.find(commands,"goal"));assertEquals("native-goal",NativeSlashCommand.find(commands,"native-goal").name);
        assertTrue(NativeSlashCommand.supportedPolicy("goal_control"));
    }
}
