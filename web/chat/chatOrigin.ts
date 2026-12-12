// The chat origin Drive frames and talks to. A vaultdrive addition, copied into the Drive app
// beside ChatContainer.tsx by web/scripts/chat.mjs.
//
// Only the origin the server is configured with (GET /drive/v2/chat/config, VAULTDRIVE_CHAT_URL)
// counts. Nothing is derived from the host Drive happens to be reached at: a custom domain, or a
// look-alike host, must never be framed as chat and handed the chat recovery key.

const isLoopback = (host: string) => host === 'localhost' || host === '127.0.0.1' || host === '[::1]';

/** The configured chat origin, or null unless it is a bare https origin (http only on loopback). */
export const chatOriginFrom = (raw: unknown): string | null => {
    if (typeof raw !== 'string' || !raw) {
        return null;
    }
    let u: URL;
    try {
        u = new URL(raw);
    } catch {
        return null;
    }
    const ok = u.protocol === 'https:' || (u.protocol === 'http:' && isLoopback(u.hostname));
    // The server sends the bare origin; anything with a path, query, user or fragment is refused.
    return ok && u.origin !== 'null' && u.origin === raw.replace(/\/$/, '').toLowerCase() ? u.origin : null;
};
