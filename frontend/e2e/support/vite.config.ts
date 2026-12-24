import { mergeConfig } from 'vite'
import base from '../../vite.config.ts'

/** O Vite da suíte E2E: igual ao de desenvolvimento, com cache próprio.
 *
 *  O Vite 8.4 recusa um segundo dev server que use o mesmo `cacheDir` ("Found
 *  another Vite dev process…"), e a suíte tem de rodar com o servidor de quem
 *  está desenvolvendo aberto. Separar o cache resolve a causa: os dois deixam de
 *  reescrever as mesmas dependências pré-empacotadas. `--bypass-lock` só calaria
 *  o aviso, e a trava continua valendo entre duas execuções da suíte. */
export default mergeConfig(base, { cacheDir: 'node_modules/.vite-e2e' })
