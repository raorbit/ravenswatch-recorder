import { useEffect, useState } from 'react';
import {
  fetchGame,
  fetchSettings,
  nameHero,
  updateSettings,
  type GameInfo,
  type HeroInfo,
  type StatusSnapshot,
} from '../../api/client';
import { heroLabel } from '../../data/runs';
import './game-settings.css';

interface GameSettingsProps {
  // Null until the first status frame, or while the core is unreachable.
  readonly game: StatusSnapshot['game'] | null;
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function gameStatus(game: StatusSnapshot['game'] | null): {
  readonly text: string;
  readonly state: 'unknown' | 'off' | 'on';
} {
  if (game === null) return { text: 'unknown', state: 'unknown' };
  return game.connected ? { text: 'running', state: 'on' } : { text: 'not running', state: 'off' };
}

// One hero from the save: its totals, which are how to tell who it is, and a name to give it.
function HeroRow({
  hero,
  onNamed,
}: {
  readonly hero: HeroInfo;
  readonly onNamed: (game: GameInfo) => void;
}): React.JSX.Element {
  const [name, setName] = useState(hero.name ?? '');
  const [error, setError] = useState<string | null>(null);

  const save = async (): Promise<void> => {
    if (name.trim() === (hero.name ?? '')) return;
    try {
      onNamed(await nameHero(hero.id, name.trim()));
      setError(null);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  return (
    <li className="game-hero">
      <input
        className="game-input"
        value={name}
        maxLength={40}
        placeholder={heroLabel({ heroName: null, heroSlot: hero.slot })}
        aria-label={`Name of the hero with ${hero.runs} runs and ${hero.wins} wins`}
        spellCheck={false}
        onChange={(e) => setName(e.target.value)}
        onBlur={() => void save()}
        onKeyDown={(e) => {
          if (e.key === 'Enter') e.currentTarget.blur();
        }}
      />
      <span className="game-hero-totals">
        {hero.runs} runs · {hero.wins} won
      </span>
      {error !== null && (
        <span className="game-error" role="alert">
          {error}
        </span>
      )}
    </li>
  );
}

// The game panel: whether Ravenswatch is seen and where it is installed, the key that marks a moment,
// and the names of the heroes, which the save only knows by an id.
export function GameSettings({ game }: GameSettingsProps): React.JSX.Element {
  const status = gameStatus(game);
  const [info, setInfo] = useState<GameInfo | null>(null);
  const [gameDir, setGameDir] = useState('');
  const [hotkey, setHotkey] = useState('');
  const [saved, setSaved] = useState<{ gameDir: string; hotkey: string } | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    Promise.all([fetchGame(), fetchSettings()])
      .then(([g, s]) => {
        if (cancelled) return;
        setInfo(g);
        setGameDir(s.gameDir);
        setHotkey(s.markerHotkey);
        setSaved({ gameDir: s.gameDir, hotkey: s.markerHotkey });
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(errorMessage(e));
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const dirty = saved !== null && (gameDir !== saved.gameDir || hotkey !== saved.hotkey);

  const save = async (): Promise<void> => {
    try {
      const s = await updateSettings({ gameDir: gameDir.trim(), markerHotkey: hotkey.trim() });
      setGameDir(s.gameDir);
      setHotkey(s.markerHotkey);
      setSaved({ gameDir: s.gameDir, hotkey: s.markerHotkey });
      setInfo(await fetchGame());
      setError(null);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const browse = async (): Promise<void> => {
    const picked = await window.ravenrec?.selectFolder();
    if (picked) setGameDir(picked);
  };

  return (
    <section className="game-panel" aria-label="Game settings">
      <header className="game-head">
        <h2 className="game-title">Ravenswatch</h2>
        <div className="game-conn">
          <span className="game-conn-dot" data-state={status.state} aria-hidden="true" />
          <span>{status.text}</span>
        </div>
      </header>

      <form
        className="game-form"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <label className="game-label" htmlFor="game-dir">
          Game folder
        </label>
        <div className="game-row">
          <input
            id="game-dir"
            className="game-input"
            value={gameDir}
            placeholder={
              info?.dir ?? 'Not found through Steam. Choose the folder with Ravenswatch.exe.'
            }
            spellCheck={false}
            onChange={(e) => setGameDir(e.target.value)}
          />
          <button type="button" className="game-btn" onClick={() => void browse()}>
            Browse…
          </button>
        </div>
        <p className="game-desc">
          Leave it empty to find the game through Steam. The recorder reads the log and the save in
          this folder and never changes them.
        </p>

        <label className="game-label" htmlFor="game-hotkey">
          Marker key
        </label>
        <input
          id="game-hotkey"
          className="game-input game-hotkey"
          value={hotkey}
          placeholder="Off"
          spellCheck={false}
          onChange={(e) => setHotkey(e.target.value)}
        />
        <p className="game-desc">
          Press it while playing to mark a death, a boss or anything else on the timeline. For
          example F8 or Ctrl+Shift+M; empty turns it off. Other programs only lose the key while a
          run is being recorded.
        </p>

        {error !== null && (
          <p className="game-error" role="alert">
            {error}
          </p>
        )}
        <button className="game-btn game-save" type="submit" disabled={!dirty}>
          Save changes
        </button>
      </form>

      <h3 className="game-subtitle">Heroes</h3>
      <p className="game-desc">
        The save counts each hero&apos;s runs but doesn&apos;t name them. Match the totals to the
        ones in the game and name each hero once: every recording, old and new, then shows the name.
      </p>
      {info !== null && info.heroes.length === 0 && (
        <p className="game-desc">No heroes yet. They appear once the save has been read.</p>
      )}
      <ul className="game-heroes">
        {info?.heroes.map((hero) => (
          <HeroRow key={hero.id} hero={hero} onNamed={setInfo} />
        ))}
      </ul>
    </section>
  );
}
