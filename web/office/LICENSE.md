# Licenses of the office editor

Everything under `assets/office/`, except the diagram editor in `assets/office/drawio/` (Apache-2.0,
see its LICENSE.md), is licensed under the GNU Affero General Public License,
version 3 (AGPL-3.0):

- `oo/`: the ONLYOFFICE editors (sdkjs and web-apps), as modified by Euro-Office and by
  CryptPad to run without a document server. Copyright Ascensio System SIA, Euro-Office
  contributors and the XWiki CryptPad team. Source: https://github.com/cryptpad/onlyoffice-editor,
  https://github.com/Euro-Office/sdkjs, https://github.com/Euro-Office/web-apps,
  https://github.com/ONLYOFFICE/sdkjs, https://github.com/ONLYOFFICE/web-apps.
  The ONLYOFFICE logo and trademarks are not covered by this license.
- `x2t/`: ONLYOFFICE's file converter (core), compiled to WebAssembly by CryptPad.
  Source: https://github.com/cryptpad/onlyoffice-x2t-wasm, https://github.com/ONLYOFFICE/core.
- `editor.html`, `editor.js`: vaultdrive's page around the editor, which follows CryptPad's
  integration (https://github.com/cryptpad/cryptpad, www/common/onlyoffice). Source:
  https://github.com/naifqarni/vaultdrive, directory web/office.

The full license text: https://www.gnu.org/licenses/agpl-3.0.txt
