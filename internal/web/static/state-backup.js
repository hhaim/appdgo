"use strict";

(() => {
  const form = $("backup-form");
  const download = $("download-backup");
  const restore = $("restore-backup");
  const file = $("backup-file");
  const feedback = $("backup-feedback");

  function showFeedback(message, error = false) {
    feedback.textContent = message;
    feedback.classList.toggle("error", error);
    feedback.hidden = false;
  }

  function setBusy(busy) {
    download.disabled = file.disabled = busy;
    restore.disabled = busy || !file.files.length;
    form.setAttribute("aria-busy", String(busy));
  }

  file.addEventListener("change", () => setBusy(false));

  download.addEventListener("click", async () => {
    setBusy(true);
    showFeedback("Preparing backup…");
    try {
      const response = await fetch("/api/state/export", {method: "POST", headers: {"X-AppdGo": "1"}});
      if (!response.ok) {
        const result = await response.json().catch(() => ({}));
        throw new Error(result.error || `Download failed (${response.status}).`);
      }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement("a");
      link.href = url;
      link.download = response.headers.get("Content-Disposition")?.match(/filename="([^"]+)"/)?.[1] || "appdgo.backup.json";
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      showFeedback("Backup download started.");
    } catch (err) {
      showFeedback(err.message, true);
    } finally {
      setBusy(false);
    }
  });

  form.addEventListener("submit", async event => {
    event.preventDefault();
    const backup = file.files[0];
    if (restore.disabled || !backup) return;
    setBusy(true);
    showFeedback("Validating the backup and creating a recovery database…");
    try {
      const result = await api("/api/state/import", "POST", backup, "application/octet-stream");
      $("backup-database-path").textContent = result.database_path;
      $("backup-recovery").hidden = false;
      file.value = "";
      showFeedback("Recovery database created.");
    } catch (err) {
      showFeedback(err.message, true);
    } finally {
      setBusy(false);
    }
  });
})();
