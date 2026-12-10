import plugin from "@typescript-eslint/eslint-plugin";
import parser from "@typescript-eslint/parser";

export default [
    { ignores: ["out/**", "dist/**", "**/*.d.ts"] },
    {
        files: ["**/*.{js,cjs,mjs,ts,tsx}"],
        languageOptions: {
            parser,
            ecmaVersion: 2015,
            sourceType: "module",
        },
        plugins: { "@typescript-eslint": plugin },
        rules: {
            "@typescript-eslint/naming-convention": "off",
            curly: "off",
            eqeqeq: "warn",
            "no-throw-literal": "warn",
            semi: ["warn", "always"],
        },
    },
];
