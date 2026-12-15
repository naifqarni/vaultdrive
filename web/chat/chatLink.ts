// Where Conversations runs: its own app at its own address (VAULTDRIVE_CHAT_URL on the server,
// GET /chat/v1/config). Drive only links to it. A vaultdrive addition, copied into the Drive app
// by web/scripts/chat.mjs.
import { useEffect, useState } from 'react';

import { chatOriginFrom } from './chatOrigin';

type Api = <T>(args: object) => Promise<T>;

let known: Promise<string> | undefined;

/** The configured chat origin, or '' when chat is not set up (asked once per page load). */
export const getChatOrigin = (api: Api): Promise<string> => {
    known ||= api<{ ChatURL: string | null }>({ url: 'chat/v1/config', method: 'get', silence: true })
        .then(({ ChatURL }) => chatOriginFrom(ChatURL) || '')
        .catch(() => {
            known = undefined;
            return '';
        });
    return known;
};

/** The chat origin for a link, '' until known or when chat is not set up. */
export const useChatOrigin = (api: Api) => {
    const [origin, setOrigin] = useState('');
    useEffect(() => {
        let live = true;
        void getChatOrigin(api).then((o) => live && setOrigin(o));
        return () => {
            live = false;
        };
    }, []);
    return origin;
};
