package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import java.util.function.Function;
import java.util.function.Supplier;

/** An account-local view, independent of the current project and meeting archive. */
final class NativeMeetingQueueDialog {
    static void show(NativeUi ui, NativeMeetingCapture capture, Supplier<NativeMeetingNetwork.Login> login,
                     Function<String, String> projectLabel, java.util.function.Consumer<AlertDialog> opened,
                     java.util.function.Consumer<AlertDialog> closed) {
        NativeMeetingNetwork.Login owner = login.get();
        if (!capture.ownsQueue(owner)) return;
        LinearLayout body = ui.column();
        body.setPadding(ui.dp(24), ui.dp(12), ui.dp(24), 0);
        ScrollView scroll = new ScrollView(ui.context);
        scroll.addView(body);
        AlertDialog queue = new AlertDialog.Builder(ui.context).setTitle(ui.t("meetings.localRecordings"))
                .setView(scroll).setPositiveButton(ui.t("Close"), null).create();
        AlertDialog[] confirm = new AlertDialog[1];
        String discard = ui.t("meetings.discardLocalRecording");
        Runnable render = () -> {
            if (!owner.equals(login.get()) || !capture.ownsQueue(owner)) { queue.dismiss(); return; }
            body.removeAllViews();
            var jobs = capture.pendingRecordings(owner);
            if (jobs.isEmpty()) body.addView(ui.text(ui.t("meetings.localRecordingsEmpty"), 14, ui.muted));
            for (var job : jobs) {
                body.addView(ui.bold(job.title(), 15));
                body.addView(ui.text(projectLabel.apply(job.scope().project()), 13, ui.muted));
                body.addView(ui.text(ui.t(job.status()), 13, ui.muted));
                java.util.function.Consumer<Boolean> resolve = shouldDiscard -> {
                    if (!queue.isShowing() || !owner.equals(login.get())) return;
                    capture.resolveLocal(owner, job.scope(), job.key(), shouldDiscard, error -> {
                        if (queue.isShowing() && owner.equals(login.get()) && capture.ownsQueue(owner))
                            android.widget.Toast.makeText(ui.context, ui.t("meetings.localActionFailed"), android.widget.Toast.LENGTH_SHORT).show();
                    });
                };
                if (job.canRetry()) body.addView(ui.quietButton(ui.t("Retry"), () -> resolve.accept(false)));
                var remove = ui.quietButton(discard, () -> {
                    if (!owner.equals(login.get()) || !capture.ownsQueue(owner)) { queue.dismiss(); return; }
                    if (confirm[0] != null) return;
                    AlertDialog child = new AlertDialog.Builder(ui.context).setTitle(discard)
                            .setMessage(ui.t("meetings.discardLocalRecordingConfirm")).setNegativeButton(ui.t("Cancel"), null)
                            .setPositiveButton(discard, (dialog, which) -> resolve.accept(true)).create();
                    confirm[0] = child;
                    child.setOnDismissListener(dialog -> { if (confirm[0] == child) confirm[0] = null; });
                    child.show();
                });
                remove.setEnabled(job.canDiscard());
                body.addView(remove);
                body.addView(ui.divider());
                body.addView(ui.space(10));
            }
        };
        queue.setOnDismissListener(dialog -> {
            capture.remove(render);
            if (confirm[0] != null) confirm[0].dismiss();
            closed.accept(queue);
        });
        opened.accept(queue);
        queue.show();
        capture.observe(render);
        render.run();
    }
}
