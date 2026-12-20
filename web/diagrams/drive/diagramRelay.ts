// Co-editing for the diagram editor: the connection to the server's relay and the encryption of
// the messages. A vaultdrive addition, copied into the Drive app by web/scripts/diagrams.mjs.
//
// The relay is the one the office editor uses (docs/office-relay.md): a room per file, which
// orders opaque messages and forwards them; it cannot read them. Unlike the office editor, the
// connection lives here in the Drive page, not in the editor's frame: draw.io only ever gets
// plain changes to apply, never the key or the connection.
//
// Messages are AES-256-GCM, under a key derived (HKDF-SHA256) from the file's content session
// key, which only the people the file is shared with can decrypt. The salt and the additional
// data name the diagram protocol, so the key and the messages differ from the office editor's
// for the same file.
import { getDrive } from '@proton/drive/sdk';

const SALT = 'vaultdrive-diagram-relay-v1';
const AAD = new TextEncoder().encode('vaultdrive-diagram-message-v1');

export async function diagramRelayKey(nodeUid: string, volumeId: string, linkId: string) {
    const sessionKey = await getDrive().experimental.getDocsKey(nodeUid);
    const base = await crypto.subtle.importKey('raw', sessionKey.data as BufferSource, 'HKDF', false, ['deriveKey']);
    return crypto.subtle.deriveKey(
        {
            name: 'HKDF',
            hash: 'SHA-256',
            salt: new TextEncoder().encode(SALT),
            info: new TextEncoder().encode(`${volumeId}/${linkId}`),
        },
        base,
        { name: 'AES-GCM', length: 256 },
        false,
        ['encrypt', 'decrypt']
    );
}

const toBase64 = (bytes: Uint8Array) => {
    let s = '';
    for (let i = 0; i < bytes.length; i += 0x8000) {
        s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
    }
    return btoa(s);
};

const fromBase64 = (text: string) => {
    const s = atob(text.replace(/-/g, '+').replace(/_/g, '/'));
    const out = new Uint8Array(s.length);
    for (let i = 0; i < s.length; i++) {
        out[i] = s.charCodeAt(i);
    }
    return out;
};

export async function seal(key: CryptoKey, value: unknown) {
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const plain = new TextEncoder().encode(JSON.stringify(value));
    const sealed = new Uint8Array(
        await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: AAD }, key, plain)
    );
    const out = new Uint8Array(iv.length + sealed.length);
    out.set(iv);
    out.set(sealed, iv.length);
    return toBase64(out);
}

// The message, or undefined when it does not decrypt (not from someone with the file's key).
export async function unseal(key: CryptoKey, d: string): Promise<any> {
    try {
        const bytes = fromBase64(d);
        const plain = await crypto.subtle.decrypt(
            { name: 'AES-GCM', iv: bytes.subarray(0, 12), additionalData: AAD },
            key,
            bytes.subarray(12)
        );
        return JSON.parse(new TextDecoder().decode(plain));
    } catch {
        return undefined;
    }
}

export type RelayMember = { id: number; user: string; name: string; write: boolean };

export type RelayFrame =
    | {
          t: 'welcome';
          room: string;
          you: number;
          write: boolean;
          members: RelayMember[];
          cp: { rev: string; seq: number };
          log: { seq: number; from: number; d: string }[];
          seq: number;
      }
    | { t: 'm'; seq: number; from: number; d: string }
    | { t: 'cp'; rev: string; seq: number }
    | { t: 'p'; from: number; d: string }
    | { t: 'join'; member: RelayMember }
    | { t: 'leave'; id: number }
    | { t: 'error'; code: string };

type Handlers = {
    // Frames in the order the relay sent them.
    frame: (f: RelayFrame) => void;
    // reconnecting: the connection dropped and is being opened again; online: open again;
    // gone: closed for good (rights changed, signed out, too many connections).
    state: (s: 'reconnecting' | 'online' | 'gone', reason?: string) => void;
};

// One connection to a file's room, opened again after a drop (1 s, 2 s, 4 s ... up to 30 s apart).
export class DiagramRelay {
    private ws?: WebSocket;
    private closed = false;
    private retry = 0;
    private timer?: ReturnType<typeof setTimeout>;

    constructor(
        // A fresh websocket address (a token lasts 5 minutes) or a permanent refusal.
        private address: () => Promise<{ url: string; write: boolean }>,
        private on: Handlers
    ) {}

    get open() {
        return this.ws?.readyState === WebSocket.OPEN;
    }

    async connect() {
        if (this.closed) {
            return;
        }
        let url: string;
        try {
            ({ url } = await this.address());
        } catch (e: any) {
            const status = e?.status ?? e?.response?.status;
            if (status === 401 || status === 403 || status === 404 || status === 422) {
                this.close();
                this.on.state('gone', String(e?.message || status));
                return;
            }
            this.again();
            return;
        }
        if (this.closed) {
            return;
        }
        const ws = new WebSocket(url);
        this.ws = ws;
        ws.onmessage = (ev) => {
            if (typeof ev.data !== 'string') {
                return;
            }
            let f: RelayFrame;
            try {
                f = JSON.parse(ev.data);
            } catch {
                return;
            }
            if (f.t === 'welcome') {
                this.retry = 0;
                this.on.state('online');
            }
            this.on.frame(f);
        };
        ws.onclose = (ev) => {
            if (this.ws !== ws || this.closed) {
                return;
            }
            this.ws = undefined;
            // The relay closes with a reason when the person's rights changed or there are too
            // many connections; only a slow reader is worth trying again.
            if (ev.reason && ev.reason !== 'Client is not reading fast enough') {
                this.close();
                this.on.state('gone', ev.reason);
                return;
            }
            this.on.state('reconnecting');
            this.again();
        };
    }

    private again() {
        if (this.closed) {
            return;
        }
        const wait = Math.min(30_000, 1000 * 2 ** this.retry++);
        this.timer = setTimeout(() => void this.connect(), wait);
    }

    send(frame: Record<string, unknown>) {
        if (this.ws?.readyState === WebSocket.OPEN) {
            this.ws.send(JSON.stringify(frame));
            return true;
        }
        return false;
    }

    close() {
        this.closed = true;
        clearTimeout(this.timer);
        const ws = this.ws;
        this.ws = undefined;
        ws?.close();
    }
}
