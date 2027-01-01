import { useEffect, useState } from 'react';
import './general-settings.css';
import { useLibraryStore } from '../../store/library';
import { isDryRun } from '../../lib/dry-run';
import { updateSummary } from '../../lib/update-summary';

// General (app behavior) settings. These are OS/window-level prefs the Electron main
// process owns over IPC (window.ravenrec), NOT the core's /settings — launch-at-login,
// auto-update and tray behavior are desktop concerns the core knows nothing about. Outside
// Electron (plain browser dev) window.ravenrec is undefined, so the controls degrade to disabled.

export function GeneralSettings(): React.JSX.Element {
  // null = not yet loaded (the toggle is disabled until we know the real OS state).
  const [launchAtLogin, setLaunchAtLogin] = useState<boolean | null>(null);
  const [busy, setBusy] = useState(false);
  const [autoUpdate, setAutoUpdate] = useState<boolean | null>(null);
  const [autoUpdateBusy, setAutoUpdateBusy] = useState(false);
  // Live update lifecycle, pushed by the shell into the library store.
  const update = useLibraryStore((s) => s.update);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      const v = (await window.ravenrec?.getLaunchAtLogin?.()) ?? false;
      if (!cancelled) setLaunchAtLogin(v);
    })();
    void (async () => {
      const v = (await window.ravenrec?.getAutoUpdate?.()) ?? false;
      if (!cancelled) setAutoUpdate(v);
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  const toggleLaunch = async (next: boolean): Promise<void> => {
    if (!window.ravenrec?.setLaunchAtLogin) return;
    setBusy(true);
    setLaunchAtLogin(next); // optimistic
    try {
      // The main process returns the value it actually applied; trust it over the guess.
      const applied = await window.ravenrec.setLaunchAtLogin(next);
      setLaunchAtLogin(applied);
    } finally {
      setBusy(false);
    }
  };

  const toggleAutoUpdate = async (next: boolean): Promise<void> => {
    if (!window.ravenrec?.setAutoUpdate) return;
    setAutoUpdateBusy(true);
    setAutoUpdate(next); // optimistic
    try {
      const applied = await window.ravenrec.setAutoUpdate(next);
      setAutoUpdate(applied);
    } finally {
      setAutoUpdateBusy(false);
    }
  };

  const available = typeof window.ravenrec?.setLaunchAtLogin === 'function';
  const on = launchAtLogin === true;

  const canUpdate =
    typeof window.ravenrec?.setAutoUpdate === 'function' &&
    update?.noUpdater !== true &&
    !isDryRun(update);
  const autoOn = autoUpdate === true;
  const summary = updateSummary(update, autoOn);
  const status = update?.status ?? 'idle';
  const checking = status === 'checking' || status === 'downloading';
  const downloaded = status === 'downloaded';
  const offered = downloaded || status === 'available';

  return (
    <section className="gen-panel" aria-label="General settings">
      <header className="gen-panel-head">
        <h2 className="gen-panel-title">General</h2>
      </header>

      <div className="gen-row">
        <div className="gen-row-text">
          <div className="gen-row-title">Launch at login</div>
          <p className="gen-row-desc">
            Start Ravenswatch Recorder automatically when you sign in to Windows, hidden in the
            system tray so it's ready to record without opening a window.
          </p>
        </div>
        <button
          type="button"
          className="gen-switch"
          role="switch"
          aria-checked={on}
          aria-label="Launch at login"
          data-on={on ? 'true' : 'false'}
          disabled={!available || busy || launchAtLogin === null}
          onClick={() => void toggleLaunch(!on)}
        >
          <span className="gen-switch-knob" aria-hidden="true" />
        </button>
      </div>

      <div className="gen-row">
        <div className="gen-row-text">
          <div className="gen-row-title">Automatic updates</div>
          <p className="gen-row-desc">
            Look for new versions on GitHub every few hours, download them in the background, and
            install them while the app sits idle in the tray. Updates never interrupt a run.
          </p>
        </div>
        <button
          type="button"
          className="gen-switch"
          role="switch"
          aria-checked={autoOn}
          aria-label="Automatic updates"
          data-on={autoOn ? 'true' : 'false'}
          disabled={!canUpdate || autoUpdateBusy || autoUpdate === null}
          onClick={() => void toggleAutoUpdate(!autoOn)}
        >
          <span className="gen-switch-knob" aria-hidden="true" />
        </button>
      </div>

      <div className="gen-note" role="note">
        <div className="gen-update-head">
          <div className="gen-note-title" data-ready={downloaded ? 'true' : 'false'}>
            {summary.title}
          </div>
          {canUpdate && (
            <button
              type="button"
              className="gen-linkbtn"
              disabled={checking}
              onClick={() => void window.ravenrec?.checkForUpdates?.()}
            >
              Check now
            </button>
          )}
        </div>
        <p className="gen-row-desc">{summary.desc}</p>
        {downloaded && update?.recording === true && (
          <p className="gen-row-desc gen-update-warn">
            Can't restart while a run is recording. Try again once it ends.
          </p>
        )}
        {downloaded && update?.unreachable === true && (
          <p className="gen-row-desc gen-update-warn">
            Can't restart right now: the recorder isn't responding. Try again in a moment.
          </p>
        )}
        {offered && (
          <div className="gen-update-actions">
            {downloaded && (
              <button
                type="button"
                className="gen-action-btn"
                onClick={() => void window.ravenrec?.installUpdateNow?.()}
              >
                Restart to update
              </button>
            )}
            {update?.version && (
              <button
                type="button"
                className="gen-linkbtn"
                onClick={() => void window.ravenrec?.openReleaseNotes?.(update.version)}
              >
                Release page
              </button>
            )}
          </div>
        )}
      </div>

      <div className="gen-note" role="note">
        <div className="gen-note-title">Closing the window</div>
        <p className="gen-row-desc">
          Closing the window keeps Ravenswatch Recorder running in the system tray so it can keep
          recording your runs. Click the tray icon to reopen it, or right-click it and choose{' '}
          <strong>Quit</strong> to exit completely.
        </p>
      </div>
    </section>
  );
}
