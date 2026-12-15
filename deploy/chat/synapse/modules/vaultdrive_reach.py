"""vaultdrive Conversations: people only reach who Drive lets them reach.

Every organization shares this chat server, and a chat ID follows from an
email address, so without a rule anyone could invite or message anyone else's
people. This Synapse module asks Drive before an invitation goes through
(POST /chat/v1/reach, internal/server/chat_reach.go): the same reach as
a Drive invitation, so the same organization, a linked one, or two people who
are in no organization.

  - Inviting someone (a new direct message or a room invitation) needs Drive's
    yes for inviter -> invitee.
  - Joining a room without an invitation needs Drive's yes for the room's
    creator -> the person joining, so a room cannot be opened up to another
    organization by making it public. Rooms the chat server's own admin made
    (each organization's space and #general) are joined as Drive arranges.
  - The server's room directory, which every organization would see, takes
    no rooms at all: room_list_publication_rules in homeserver.yaml.
  - Asking to join a room (a knock, whose reason reaches the room's members)
    needs Drive's yes for the room's creator -> the person knocking.
  - Invitations by email address (third-party invites) are off.

The chat server's admin (the bot Drive works through) is not asked about:
Synapse does not run these checks for server admins. When Drive cannot be
asked, the answer is no.

homeserver.yaml (rendered by deploy/chat/scripts/render.sh):

    modules:
      - module: vaultdrive_reach.VaultdriveReach
        config:
          drive_url: http://vaultdrive:8080
          token: <hex, from the chat secret>
"""

import logging
import time
from typing import Any, Dict, Optional, Tuple

from synapse.module_api import NOT_SPAM, ModuleApi, errors

logger = logging.getLogger(__name__)

# How long an answer from Drive is reused. Short: people leave organizations.
CACHE_SECONDS = 30.0
CACHE_MAX = 4096


class VaultdriveReach:
    def __init__(self, config: Dict[str, Any], api: ModuleApi):
        self._api = api
        self._url = config["drive_url"].rstrip("/") + "/chat/v1/reach"
        self._headers = {b"Authorization": [("Bearer " + config["token"]).encode()]}
        self._cache: Dict[Tuple[str, str], Tuple[float, bool]] = {}
        api.register_spam_checker_callbacks(
            user_may_invite=self.user_may_invite,
            user_may_send_3pid_invite=self.user_may_send_3pid_invite,
            user_may_join_room=self.user_may_join_room,
        )
        # Knocks get no spam check of their own: they are looked at as events.
        api.register_third_party_rules_callbacks(check_event_allowed=self.check_event_allowed)

    @staticmethod
    def parse_config(config: Dict[str, Any]) -> Dict[str, Any]:
        for key in ("drive_url", "token"):
            if not isinstance(config.get(key), str) or not config[key]:
                raise ValueError("vaultdrive_reach: %s is not set" % key)
        if not config["drive_url"].startswith(("http://", "https://")):
            raise ValueError("vaultdrive_reach: drive_url must be an http(s) address")
        return config

    async def _allowed(self, sender: str, target: str) -> bool:
        if sender == target:
            return True
        now = time.monotonic()
        hit = self._cache.get((sender, target))
        if hit is not None and now - hit[0] < CACHE_SECONDS:
            return hit[1]
        try:
            res = await self._api.http_client.post_json_get_json(
                self._url, {"From": sender, "To": target}, headers=self._headers
            )
            allowed = res.get("Allowed") is True
        except Exception as e:  # Drive is down or refused: nobody new is reached
            logger.warning("vaultdrive_reach: could not ask Drive (%s): refusing %s -> %s", e, sender, target)
            return False
        if len(self._cache) >= CACHE_MAX:
            self._cache.clear()
        self._cache[(sender, target)] = (now, allowed)
        return allowed

    async def user_may_invite(self, inviter: str, invitee: str, room_id: str):
        if await self._allowed(inviter, invitee):
            return NOT_SPAM
        logger.info("vaultdrive_reach: invitation refused: %s -> %s in %s", inviter, invitee, room_id)
        return errors.Codes.FORBIDDEN

    async def user_may_send_3pid_invite(self, inviter: str, medium: str, address: str, room_id: str):
        return errors.Codes.FORBIDDEN

    async def _creator(self, room_id: str) -> Optional[str]:
        state = await self._api.get_room_state(room_id, [("m.room.create", "")])
        create = state.get(("m.room.create", ""))
        return create.sender if create is not None else None

    async def user_may_join_room(self, user_id: str, room_id: str, is_invited: bool):
        if is_invited:
            return NOT_SPAM  # the invitation was checked when it was sent
        try:
            creator = await self._creator(room_id)
        except Exception as e:
            logger.warning("vaultdrive_reach: no creator for %s (%s): refusing %s", room_id, e, user_id)
            return errors.Codes.FORBIDDEN
        if creator is None:
            return errors.Codes.FORBIDDEN
        if creator == user_id or await self._api.is_user_admin(creator) or await self._allowed(creator, user_id):
            return NOT_SPAM
        logger.info("vaultdrive_reach: join refused: %s into %s made by %s", user_id, room_id, creator)
        return errors.Codes.FORBIDDEN

    async def check_event_allowed(self, event, state_events):
        """A knock (asking to join; its reason reaches the room's members) needs
        Drive's yes for the room's creator -> the person knocking."""
        if event.type != "m.room.member" or (event.content or {}).get("membership") != "knock":
            return True, None
        create = state_events.get(("m.room.create", ""))
        creator = create.sender if create is not None else None
        if creator is not None and (creator == event.sender or await self._allowed(creator, event.sender)):
            return True, None
        logger.info("vaultdrive_reach: knock refused: %s on %s", event.sender, event.room_id)
        return False, None
