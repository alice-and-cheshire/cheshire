// ESLint for the UI: React hooks rules (eslint-plugin-react-hooks, the recommended set). TypeScript 7 is a native
// compiler without the JS API that typescript-eslint relies on, so the sources are parsed by
// Babel (parser only: tsc checks the types in npm run check).
import babelParser from "@babel/eslint-parser";
import reactHooks from "eslint-plugin-react-hooks";

export default [
  { ignores: ["dist/", "node_modules/", "coverage/"] },
  {
    files: ["**/*.{ts,tsx,js}"],
    languageOptions: {
      parser: babelParser,
      parserOptions: {
        requireConfigFile: false,
        babelOptions: { babelrc: false, configFile: false, parserOpts: { plugins: ["typescript", "jsx"] } },
      },
    },
    linterOptions: { reportUnusedDisableDirectives: "error" },
    plugins: { "react-hooks": reactHooks },
    // The recommended set: hooks rules and the React Compiler checks (effects, refs,
    // render purity).
    rules: { ...reactHooks.configs.recommended.rules },
  },
];
