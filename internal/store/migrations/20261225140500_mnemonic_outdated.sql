-- A recovery phrase saved before a user key was added (the post-quantum key
-- the web apps add after sign-in) has no copy of that key, so it cannot
-- reset the account: the reset must name every user key. Such phrases are
-- outdated (status 2), as POST core/v4/keys/user now marks them; the apps
-- then say so and offer a new phrase. Their key copies stay, to reactivate
-- old keys.
UPDATE mnemonics SET status = 2
WHERE status = 3
  AND EXISTS (
    SELECT 1 FROM user_keys k
    WHERE k.user_id = mnemonics.user_id
      AND NOT EXISTS (
        SELECT 1 FROM mnemonic_keys m
        WHERE m.user_id = k.user_id AND m.key_id = k.id
      )
  );
