/**
 * Utility for automatically suggesting a collection / group name
 * from a list of selected comic or novel titles.
 */

const BRACKET_PATTERN = /\[[^\]]*\]|【[^】]*】/g;
const BRACKET_CAPTURE_PATTERN = /\[([^\]]*)\]|【([^】]*)】/g;

const EDGE_PUNCT_PATTERN = /^[\s\-_~·/\\:：,，.。()（）]+|[\s\-_~·/\\:：,，.。()（）]+$/g;
const TRAILING_PREFIX_ENGLISH = /(?:^|[\s\-_~·/\\:：,，.。()（）])(?:vol\.?|part|ch\.?|episode|ep\.?)$/i;
const TRAILING_PREFIX_HASH = /#$/;
const TRAILING_PREFIX_DI = /第$/;

const SINGLE_TRAILING_VOLUME_PATTERNS: RegExp[] = [
  /第\s*\d+\s*[卷话話部册冊回集]?$/,
  /(?:^|[\s\-_~·/\\:：,，.。()（）])(?:vol\.?|part|ch\.?|episode|ep\.?)\s*\d+$/i,
  /#\s*\d+$/,
  /\s+\d+$/,
];

const NOISE_TAGS: readonly string[] = [
  "中国翻译",
  "中国語",
  "中文",
  "汉化",
  "漢化",
  "无修正",
  "無修正",
  "无修",
  "無修",
  "dl版",
  "去码",
  "去碼",
  "扫图",
  "掃圖",
  "机翻",
  "機翻",
  "嵌字",
  "全彩",
  "步兵",
  "骑兵",
  "digital",
  "chinese",
  "decensored",
  "uncensored",
  "raw",
  "ai翻译",
  "个人",
  "個人",
  "首发",
  "首發",
];

function stripBrackets(title: string): string {
  return title.replace(BRACKET_PATTERN, " ").replace(/\s+/g, " ").trim();
}

function extractBracketContents(title: string): string[] {
  const results: string[] = [];
  const regex = new RegExp(BRACKET_CAPTURE_PATTERN.source, "g");
  let match: RegExpExecArray | null;
  while ((match = regex.exec(title)) !== null) {
    const inner = (match[1] ?? match[2] ?? "").trim();
    if (inner) {
      results.push(inner);
    }
  }
  return results;
}

function isNoiseBracket(content: string): boolean {
  const lower = content.toLowerCase();
  return NOISE_TAGS.some((tag) => lower.includes(tag));
}

function countEffectiveChars(str: string): number {
  return Array.from(str.replace(/\s+/g, "")).length;
}

function cleanCommonString(raw: string): string {
  let current = raw;
  let prev = "";
  while (current !== prev) {
    prev = current;
    current = current.replace(EDGE_PUNCT_PATTERN, "");
    current = current.replace(TRAILING_PREFIX_ENGLISH, "");
    current = current.replace(TRAILING_PREFIX_HASH, "");
    current = current.replace(TRAILING_PREFIX_DI, "");
    current = current.replace(EDGE_PUNCT_PATTERN, "");
  }
  return current.trim();
}

function cleanSingleTitle(raw: string): string {
  let current = raw;
  let prev = "";
  while (current !== prev) {
    prev = current;
    current = current.replace(EDGE_PUNCT_PATTERN, "");
    for (const pattern of SINGLE_TRAILING_VOLUME_PATTERNS) {
      current = current.replace(pattern, "");
    }
    current = cleanCommonString(current);
  }
  return current.trim();
}

/**
 * Computes the longest common substring across all strings using
 * case-insensitive comparison while preserving original casing from the first string.
 */
function longestCommonSubstring(strings: string[]): string {
  if (strings.length === 0) return "";
  if (strings.length === 1) return strings[0];

  const firstChars = Array.from(strings[0]);
  const firstLower = firstChars.map((ch) => ch.toLowerCase());
  const restLower = strings.slice(1).map((s) => s.toLowerCase());

  const maxLen = Math.min(firstChars.length, ...restLower.map((s) => Array.from(s).length));
  if (maxLen === 0) return "";

  let low = 1;
  let high = maxLen;
  let bestStart = 0;
  let bestLen = 0;

  while (low <= high) {
    const mid = (low + high) >>> 1;
    let foundStart = -1;

    for (let i = 0; i <= firstLower.length - mid; i++) {
      const candidate = firstLower.slice(i, i + mid).join("");
      if (restLower.every((target) => target.includes(candidate))) {
        foundStart = i;
        break;
      }
    }

    if (foundStart !== -1) {
      bestStart = foundStart;
      bestLen = mid;
      low = mid + 1;
    } else {
      high = mid - 1;
    }
  }

  return bestLen > 0 ? firstChars.slice(bestStart, bestStart + bestLen).join("") : "";
}

/**
 * Suggests a collection / group name from a list of selected item titles.
 */
export function suggestGroupName(titles: string[]): string {
  const validTitles = titles.map((t) => t.trim()).filter(Boolean);
  if (validTitles.length === 0) return "";

  // Single-title fallback
  if (validTitles.length === 1) {
    const single = validTitles[0];
    const stripped = cleanSingleTitle(stripBrackets(single));
    if (stripped) {
      return stripped;
    }
    const brackets = extractBracketContents(single);
    const nonNoise = brackets.find((b) => !isNoiseBracket(b));
    return nonNoise ?? single;
  }

  // Priority 1: Non-bracket common substring with > 5 effective chars
  const strippedTitles = validTitles.map(stripBrackets);
  const rawCommon = longestCommonSubstring(strippedTitles);
  const cleanedCommon = cleanCommonString(rawCommon);
  if (countEffectiveChars(cleanedCommon) > 5) {
    return cleanedCommon;
  }

  // Priority 2: Common bracket content across all titles
  const firstBrackets = extractBracketContents(validTitles[0]);
  if (firstBrackets.length > 0) {
    const restBracketSets = validTitles
      .slice(1)
      .map((t) => new Set(extractBracketContents(t).map((b) => b.toLowerCase())));

    const seen = new Set<string>();
    const commonBrackets: string[] = [];
    for (const content of firstBrackets) {
      const key = content.toLowerCase();
      if (seen.has(key)) continue;
      if (restBracketSets.every((set) => set.has(key))) {
        seen.add(key);
        commonBrackets.push(content);
      }
    }

    if (commonBrackets.length > 0) {
      const nonNoise = commonBrackets.find((b) => !isNoiseBracket(b));
      return nonNoise ?? commonBrackets[0];
    }
  }

  return "";
}
