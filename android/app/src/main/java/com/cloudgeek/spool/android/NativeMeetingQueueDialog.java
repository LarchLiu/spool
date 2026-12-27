package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import java.util.function.Function;
import java.util.function.Supplier;

/** An account-local view, independent of the current project and meeting archive. */
final class NativeMeetingQueueDialog {
    static void show(NativeUi parent, NativeMeetingCapture capture, Supplier<NativeMeetingNetwork.Login> login,
                     Function<String, String> projectLabel, java.util.function.Consumer<AlertDialog> opened,
                     java.util.function.Consumer<AlertDialog> closed) {
        NativeMeetingNetwork.Login owner = login.get();
        if (!capture.ownsQueue(owner)) return;
        LinearLayout body = parent.column();
        NativeDomainPresentation presentation = new NativeDomainPresentation(parent, body);
        NativeUi ui = presentation.ui;
        body.setPadding(ui.dp(24), ui.dp(12), ui.dp(24), 0);
        presentation.padding(body, 12, 0);
        ScrollView scroll = NativeDomainPresentation.scroll(ui);
        scroll.addView(body);
        AlertDialog queue = new AlertDialog.Builder(ui.context).setTitle(ui.t("meetings.localRecordings"))
                .setView(scroll).setPositiveButton(ui.t("Close"), null).create();
        AlertDialog[] confirm = new AlertDialog[1];
        String discard = ui.t("meetings.discardLocalRecording");
        Runnable render = () -> {
            if (!owner.equals(login.get()) || !capture.ownsQueue(owner)) { queue.dismiss(); return; }
            body.removeAllViews();
            var jobs = capture.pendingRecordings(owner);
            if (jobs.isEmpty()) body.addView(presentation.label(ui.t("meetings.localRecordingsEmpty"), "text.secondary"));
            for (var job : jobs) {
                body.addView(presentation.label(job.title(), "text.label"));
                body.addView(presentation.label(projectLabel.apply(job.scope().project()), "text.secondary"));
                body.addView(presentation.label(ui.t(job.status()), "text.secondary"));
                java.util.function.Consumer<Boolean> resolve = shouldDiscard -> {
                    if (!queue.isShowing() || !owner.equals(login.get())) return;
                    capture.resolveLocal(owner, job.scope(), job.key(), shouldDiscard, error -> {
                        if (queue.isShowing() && owner.equals(login.get()) && capture.ownsQueue(owner))
                            android.widget.Toast.makeText(ui.context, ui.t("meetings.localActionFailed"), android.widget.Toast.LENGTH_SHORT).show();
                    });
                };
                if (job.canRetry()) body.addView(presentation.quiet(ui.t("Retry"), () -> resolve.accept(false)));
                var remove = presentation.quiet(discard, () -> {
                    if (!owner.equals(login.get()) || !capture.ownsQueue(owner)) { queue.dismiss(); return; }
                    if (confirm[0] != null) return;
                    AlertDialog child = new AlertDialog.Builder(ui.context).setTitle(discard)
                            .setMessage(ui.t("meetings.discardLocalRecordingConfirm")).setNegativeButton(ui.t("Cancel"), null)
                            .setPositiveButton(discard, (dialog, which) -> resolve.accept(true)).create();
                    confirm[0] = child;
                    NativeDomainPresentation[] owned = new NativeDomainPresentation[1];
                    child.setOnDismissListener(dialog -> { if (confirm[0] == child) confirm[0] = null; if (owned[0] != null) owned[0].close(); });
                    child.show(); owned[0] = NativeDomainPresentation.alert(ui, child);
                });
                remove.setEnabled(job.canDiscard());
                body.addView(remove);
                body.addView(ui.divider());
                body.addView(presentation.gap(10));
            }
        };
        queue.setOnDismissListener(dialog -> {
            capture.remove(render); presentation.close();
            if (confirm[0] != null) confirm[0].dismiss();
            closed.accept(queue);
        });
        opened.accept(queue);
        queue.show(); presentation.chrome(queue);
        capture.observe(render);
        render.run();
    }
}
