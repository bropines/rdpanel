import { describe, expect, it } from "vitest";

import { mcpSnippets } from "./McpConnectSection";

const URL = "https://desk-admin.example.com/";
const MCP = "https://desk-admin.example.com/api/v1/mcp";
const TOKEN = "rdp_abcdef0123456789";

describe("mcpSnippets", () => {
  it("fills a created token into the inline commands", () => {
    const s = mcpSnippets(URL, MCP, TOKEN);
    expect(s.httpClaudeCode).toContain(`Bearer ${TOKEN}`);
    expect(s.localClaudeCode).toContain(`RDPANEL_TOKEN=${TOKEN}`);
    expect(s.localClaudeCode).toContain("RDPANEL_URL=https://desk-admin.example.com ");
    expect(JSON.parse(s.localDesktop).mcpServers.rdpanel.env.RDPANEL_TOKEN).toBe(TOKEN);
    expect(s.setEnvPowerShell).toBe(`[Environment]::SetEnvironmentVariable("RDPANEL_TOKEN", "${TOKEN}", "User")`);
    expect(s.setEnvPosix).toContain(`'${TOKEN}' >> ~/.profile`);
  });

  it("keeps the token out of the commands meant for an agent", () => {
    const s = mcpSnippets(URL, MCP, TOKEN);
    for (const v of [s.envHttpClaudeCode, s.envHttpProject, s.envLocalClaudeCode]) {
      expect(v).not.toContain(TOKEN);
    }
    expect(s.envHttpClaudeCode).toContain("Bearer ${RDPANEL_TOKEN}");
    // Single quotes: the shell must not expand the variable at add time.
    expect(s.envHttpClaudeCode).toMatch(/^claude mcp add-json rdpanel --scope user '\{.*\}'$/);
    const project = JSON.parse(s.envHttpProject).mcpServers.rdpanel;
    expect(project).toEqual({ type: "http", url: MCP, headers: { Authorization: "Bearer ${RDPANEL_TOKEN}" } });
    expect(s.envLocalClaudeCode).toBe("claude mcp add rdpanel --scope user -- rdpanel mcp --url https://desk-admin.example.com");
  });

  it("uses the placeholder without a token and adds --allow-write for write tokens", () => {
    const s = mcpSnippets(URL, null, null, true);
    expect(s.httpClaudeCode).toBe("");
    expect(s.envHttpClaudeCode).toBe("");
    expect(s.localClaudeCode).toContain("RDPANEL_TOKEN=rdp_...");
    expect(s.localClaudeCode.endsWith("rdpanel mcp --allow-write")).toBe(true);
    expect(s.envLocalClaudeCode.endsWith("--allow-write")).toBe(true);
    expect(JSON.parse(s.localDesktop).mcpServers.rdpanel.args).toContain("--allow-write");
  });
});
