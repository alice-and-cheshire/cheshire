import type { SpotifyAccount } from "../api/types";
import { plural } from "./format";

// Spotify accounts in the UI (docs/spotify.md, "Several accounts"): what is up with an account and what
// this user may do with it. The rights here only avoid showing extra buttons:
// the hub decides (a member touches only their own person's account, the admin assigns the default
// and the people).

export interface Viewer {
  isAdmin: boolean;
  /** The person the user is linked to. */
  personId?: string;
}

export type Tone = "ok" | "warn" | "bad" | "muted";

export interface AccountState {
  tone: Tone;
  text: string;
  hint?: string;
}

/** Whether the account can play and what is in the way, in one phrase. */
export function accountState(a: SpotifyAccount, now = Date.now()): AccountState {
  if (!a.token_ok) {
    return { tone: "bad", text: "нужна привязка заново", hint: "токен не расшифровывается ключом хаба" };
  }
  if (a.default) {
    return { tone: "ok", text: "играет через станции", hint: "устройства Spotify Connect названы именами станций" };
  }
  if (a.paired) {
    if (a.running && a.station) return { tone: "ok", text: `играет: ${a.station}` };
    return { tone: "ok", text: "колонки подключены" };
  }
  if (a.pairing_until && Date.parse(a.pairing_until) > now) {
    return { tone: "warn", text: `ждёт: выберите «${a.device ?? ""}» в Spotify`, hint: pairingHint(a.device ?? "") };
  }
  return { tone: "warn", text: "колонки не подключены", hint: "пока не подключены, этот человек слушает аккаунт по умолчанию" };
}

/** What to do on the phone so the account's personal device signs in to it. */
export function pairingHint(device: string): string {
  return `На телефоне в домашней Wi-Fi откройте Spotify под этим аккаунтом → «Устройства» → «${device}». ` +
    "Один раз: дальше колонки играют этот аккаунт сами.";
}

export interface AccountActions {
  /** Relink (the same Spotify account). */
  relink: boolean;
  /** Connect the personal device to the speakers. */
  pair: boolean;
  unlink: boolean;
  setDefault: boolean;
  /** Assign a person. */
  assign: boolean;
}

/** One's own account: any for the admin, their person's account for a member. */
export function isOwn(a: Pick<SpotifyAccount, "person_id">, v: Viewer): boolean {
  return v.isAdmin || (Boolean(a.person_id) && a.person_id === v.personId);
}

export function accountActions(a: SpotifyAccount, v: Viewer): AccountActions {
  const own = isOwn(a, v);
  return {
    relink: own,
    pair: own && !a.default && a.token_ok && !a.paired,
    unlink: own && (!a.default || v.isAdmin),
    setDefault: v.isAdmin && !a.default && a.token_ok,
    assign: v.isAdmin,
  };
}

/** A person's account. */
export function accountOf(accounts: SpotifyAccount[], personId: string): SpotifyAccount | undefined {
  return accounts.find((a) => a.person_id === personId);
}

/** Link an account to a person: they have none yet, and it is the user themselves or the admin. */
export function canLinkFor(personId: string, accounts: SpotifyAccount[], v: Viewer): boolean {
  if (accountOf(accounts, personId)) return false;
  return v.isAdmin || personId === v.personId;
}

export interface PersonOption {
  id: string;
  name: string;
}

/** Who can be assigned to an account: people without an account and whoever already has this one. */
export function assignablePeople(people: PersonOption[], accounts: SpotifyAccount[], current?: string): PersonOption[] {
  const taken = new Set(accounts.map((a) => a.person_id).filter((id): id is string => Boolean(id) && id !== current));
  return people.filter((p) => !taken.has(p.id));
}

/** A line about the set: «2 аккаунта, по умолчанию — Общий». */
export function accountsSummary(accounts: SpotifyAccount[]): string {
  if (accounts.length === 0) return "аккаунтов нет";
  const def = accounts.find((a) => a.default);
  const n = `${accounts.length} ${plural(accounts.length, ["аккаунт", "аккаунта", "аккаунтов"])}`;
  return def ? `${n}, по умолчанию — ${def.label}` : n;
}
