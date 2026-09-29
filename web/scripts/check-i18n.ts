import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import ts from "typescript";

const sourceRoot = fileURLToPath(new URL("../src", import.meta.url));
const i18nPath = join(sourceRoot, "i18n.tsx");
const i18nSource = ts.createSourceFile(
  "i18n.tsx",
  readFileSync(i18nPath, "utf8"),
  ts.ScriptTarget.Latest,
  true,
  ts.ScriptKind.TSX,
);
const englishKeys = new Set<string>();

function collectEnglishKeys(node: ts.Node) {
  if (
    ts.isVariableDeclaration(node) &&
    node.name.getText(i18nSource) === "en" &&
    node.initializer &&
    ts.isObjectLiteralExpression(node.initializer)
  ) {
    for (const property of node.initializer.properties) {
      if (!ts.isPropertyAssignment(property)) continue;
      if (ts.isStringLiteral(property.name) || ts.isNoSubstitutionTemplateLiteral(property.name)) {
        englishKeys.add(property.name.text);
      }
    }
    return;
  }
  ts.forEachChild(node, collectEnglishKeys);
}

collectEnglishKeys(i18nSource);

const missing = new Set<string>();
const relativeFiles = readdirSync(sourceRoot, { recursive: true, encoding: "utf8" })
  .filter((relative) => /\.(ts|tsx)$/.test(relative) && relative !== "i18n.tsx");

for (const relative of relativeFiles) {
  const path = join(sourceRoot, relative);
  const source = ts.createSourceFile(
    relative,
    readFileSync(path, "utf8"),
    ts.ScriptTarget.Latest,
    true,
    relative.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  );
  const report = (node: ts.Node, value: string, reason: string) => {
    const line = source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1;
    missing.add(`${relative}:${line} ${reason}: ${value}`);
  };
  const visit = (node: ts.Node) => {
    if (
      (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) &&
      /[\u3400-\u9fff]/.test(node.text) &&
      !englishKeys.has(node.text)
    ) {
      report(node, node.text, "missing English key");
    } else if (ts.isJsxText(node)) {
      const value = node.getText(source).replace(/\s+/g, " ").trim();
      if (/[\u3400-\u9fff]/.test(value)) {
        report(node, value, "raw JSX text bypasses i18n");
      }
    } else if (ts.isTemplateExpression(node)) {
      const literalText = node.head.text + node.templateSpans.map((span) => span.literal.text).join("");
      if (/[\u3400-\u9fff]/.test(literalText)) {
        report(node, literalText, "dynamic Chinese template bypasses a stable translation key");
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
}

if (missing.size > 0) {
  console.error(["i18n source check failed:", ...[...missing].sort()].join("\n"));
  process.exitCode = 1;
}
