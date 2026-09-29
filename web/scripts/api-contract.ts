import { readFile, writeFile } from "node:fs/promises";
import openapiTS, { astToString } from "openapi-typescript";
import ts from "typescript";

const source = new URL("../../docs/openapi.json", import.meta.url);
const target = new URL("../src/api/openapi.generated.ts", import.meta.url);
const ast = await openapiTS(source, {
  alphabetize: true,
  transform(schema) {
    if (schema.type === "string" && schema.format === "uint64-decimal") {
      return ts.factory.createTemplateLiteralType(ts.factory.createTemplateHead(""), [
        ts.factory.createTemplateLiteralTypeSpan(ts.factory.createKeywordTypeNode(ts.SyntaxKind.BigIntKeyword), ts.factory.createTemplateTail("")),
      ]);
    }
  },
});
const generated = "// Code generated from docs/openapi.json; DO NOT EDIT.\n" + astToString(ast);
if (process.argv.includes("--write")) {
  await writeFile(target, generated);
} else if (await readFile(target, "utf8") !== generated) {
  throw new Error("openapi.generated.ts is stale; run bun scripts/api-contract.ts --write");
}
