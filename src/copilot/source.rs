//! The site switched to prts:// in 2026. Keep maa:// as the stable on-disk
//! spelling so old queues, the editor and the new workspace share one cache.
use super::LIMIT;
use crate::{
    data::read,
    model::{home, write_json},
    update::{self, Runtime},
};
use anyhow::{Context, Result, bail, ensure};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    fs,
    path::{Component, Path, PathBuf},
    sync::atomic::{AtomicBool, Ordering},
};

pub(super) const API: &str = "https://prts.maa.plus";
const MAX_FILE: u64 = 8 << 20;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Code {
    One(u32),
    Set(u32),
}

fn number(s: &str) -> Result<u32> {
    ensure!(s.bytes().all(|b| b.is_ascii_digit()), "作业编号应为正整数");
    s.parse::<u32>()
        .ok()
        .filter(|n| *n != 0)
        .context("作业编号应为正整数")
}

pub fn code(input: &str) -> Result<Option<Code>> {
    let input = input.trim();
    if input.starts_with(['{', '/'])
        || input.starts_with("builtin://")
        || input.starts_with("local://")
    {
        return Ok(None);
    }
    let lower = input.to_ascii_lowercase();
    let s = lower.as_str();
    if s.starts_with("https://") || s.starts_with("http://") {
        let url = reqwest::Url::parse(s).context("作业站链接格式有误")?;
        ensure!(
            matches!(
                url.host_str(),
                Some("zoot.plus" | "prts.plus" | "www.zoot.plus" | "www.prts.plus")
            ),
            "只支持作业站分享链接、作业码或本地 JSON"
        );
        let route = url
            .fragment()
            .filter(|s| s.starts_with('/'))
            .unwrap_or(url.path());
        let route = route.split('?').next().unwrap_or("").trim_matches('/');
        if let Some((kind, id)) = route.split_once('/') {
            match kind {
                "operation" | "copilot" => return Ok(Some(Code::One(number(id)?))),
                "operation-set" | "set" => return Ok(Some(Code::Set(number(id)?))),
                _ => (),
            }
        }
        for (key, id) in url.query_pairs() {
            match key.as_ref() {
                "operationid" | "copilotid" | "operation" => {
                    return Ok(Some(Code::One(number(&id)?)));
                }
                "operationsetid" | "setid" | "operation-set" => {
                    return Ok(Some(Code::Set(number(&id)?)));
                }
                _ => (),
            }
        }
        bail!("请在作业站复制单份作业码或作业集码");
    }
    let prefixed = s
        .strip_prefix("maa://")
        .or_else(|| s.strip_prefix("prts://"));
    let digits = prefixed.unwrap_or(s);
    let set = digits
        .strip_prefix('s')
        .map(|s| s.strip_prefix('/').unwrap_or(s));
    let id = set.unwrap_or(digits);
    if prefixed.is_none() && (id.is_empty() || !id.bytes().all(|b| b.is_ascii_digit())) {
        return Ok(None);
    }
    let id = number(id)?;
    Ok(Some(if set.is_some() {
        Code::Set(id)
    } else {
        Code::One(id)
    }))
}

pub fn canonical(input: &str) -> Result<String> {
    let s = input.trim();
    ensure!(!s.is_empty(), "请粘贴作业码或选择作业文件");
    Ok(match code(s)? {
        Some(Code::One(id)) => format!("maa://{id}"),
        Some(Code::Set(id)) => format!("maa://s{id}"),
        None => s.to_owned(),
    })
}

// Never split a selected filename on whitespace or punctuation. A pasted JSON
// document is one source, even when it contains a code in the author's notes.
pub fn inputs(text: &str) -> Result<Vec<String>> {
    let s = text.trim().trim_start_matches('\u{feff}').trim();
    ensure!(s.len() as u64 <= MAX_FILE, "作业内容超过 8 MB");
    if s.starts_with('{') {
        return Ok(vec![s.to_owned()]);
    }
    let mut result = Vec::new();
    for line in s.lines().map(str::trim).filter(|s| !s.is_empty()) {
        if line.starts_with('/')
            || line.starts_with("builtin://")
            || line.starts_with("local://")
            || !line.contains("://") && line.to_ascii_lowercase().ends_with(".json")
        {
            result.push(line.to_owned());
            ensure!(result.len() <= LIMIT, "作业列表不能超过 {LIMIT} 项");
            continue;
        }
        let words = line
            .split(|c: char| c.is_whitespace() || "，,；;、".contains(c))
            .filter(|s| !s.is_empty());
        for word in words {
            ensure!(
                code(word)?.is_some(),
                "无法识别「{}」，请复制完整的作业码",
                clip(word, 42)
            );
            result.push(canonical(word)?);
            ensure!(result.len() <= LIMIT, "作业列表不能超过 {LIMIT} 项");
        }
    }
    ensure!(!result.is_empty(), "请粘贴作业码或选择本地 JSON");
    Ok(result)
}

pub(super) fn clip(s: &str, len: usize) -> String {
    let mut chars = s.chars();
    let mut result: String = chars.by_ref().take(len).collect();
    if chars.next().is_some() {
        result.push('…');
    }
    result
}

// Earlier MaaMac releases unpacked unflagged UTF-8 ZIP names as CP437.
// Use one stable relative key for old installs, freshly installed resources
// and rollbacks. Only reverse the mapping when the entire name is valid UTF-8.
const CP437_HIGH: &str = concat!(
    "ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒ",
    "áíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐",
    "└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀",
    "αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u{a0}",
);

pub(super) fn builtin_key(name: &str) -> String {
    if name.is_ascii() {
        return name.into();
    }
    let bytes = name
        .chars()
        .map(|c| {
            if c.is_ascii() {
                Some(c as u8)
            } else {
                CP437_HIGH
                    .chars()
                    .position(|ch| ch == c)
                    .map(|i| 128 + i as u8)
            }
        })
        .collect::<Option<Vec<_>>>();
    bytes
        .and_then(|b| String::from_utf8(b).ok())
        .unwrap_or_else(|| name.into())
}

fn legacy_name(name: &str) -> String {
    name.bytes()
        .map(|n| {
            if n < 128 {
                char::from(n)
            } else {
                CP437_HIGH.chars().nth(usize::from(n - 128)).unwrap()
            }
        })
        .collect()
}

pub fn builtin_path(rt: &Runtime, name: &str) -> Result<PathBuf> {
    let key = builtin_key(name);
    let name = Path::new(&key);
    ensure!(
        name.components().all(|c| matches!(c, Component::Normal(_)))
            && name
                .extension()
                .is_some_and(|ext| ext.eq_ignore_ascii_case("json")),
        "内置作业路径无效"
    );
    let legacy = (!key.is_ascii()).then(|| legacy_name(&key));
    for root in rt.layers().iter().rev() {
        let base = root.join("resource/copilot");
        for candidate in std::iter::once(&key).chain(&legacy) {
            let path = base.join(candidate);
            if path.is_file() {
                ensure!(
                    path.canonicalize()?.starts_with(base.canonicalize()?),
                    "内置作业路径越界"
                );
                return Ok(path);
            }
        }
    }
    bail!("当前资源中找不到该内置作业，请重新选择或同步资源")
}

pub fn path(rt: &Runtime, source: &str) -> Result<PathBuf> {
    if let Some(name) = source.strip_prefix("builtin://") {
        return builtin_path(rt, name);
    }
    if let Some(key) = source.strip_prefix("local://") {
        ensure!(
            key.len() == 64 && key.bytes().all(|b| b.is_ascii_hexdigit()),
            "本地作业标识无效"
        );
        return Ok(home().join("copilot/local").join(format!("{key}.json")));
    }
    match code(source)? {
        Some(Code::One(id)) => Ok(home().join("copilot").join(format!("{id}.json"))),
        Some(Code::Set(_)) => bail!("请先展开作业集"),
        None => {
            ensure!(
                !source.contains("://") || Path::new(source).is_absolute(),
                "不支持的作业地址"
            );
            Ok(PathBuf::from(source))
        }
    }
}

fn parse_json(bytes: &[u8]) -> Result<Value> {
    ensure!(bytes.len() as u64 <= MAX_FILE, "作业超过 8 MB");
    let data = serde_json::from_slice(bytes.strip_prefix(&[0xef, 0xbb, 0xbf]).unwrap_or(bytes))
        .context("作业 JSON 格式有误")?;
    check(&data)?;
    Ok(data)
}

pub fn check(data: &Value) -> Result<()> {
    ensure!(
        data["stage_name"]
            .as_str()
            .is_some_and(|v| !v.trim().is_empty()),
        "作业缺少关卡名 stage_name"
    );
    let has_name = |v: &Value| v["name"].as_str().is_some_and(|s| !s.trim().is_empty());
    let operators = |list: &Value| {
        list.as_array()
            .is_some_and(|rows| rows.iter().all(has_name))
    };
    ensure!(
        data["opers"].is_null() || operators(&data["opers"]),
        "作业干员列表格式有误，请检查姓名"
    );
    ensure!(
        data["groups"].is_null()
            || data["groups"].as_array().is_some_and(|groups| {
                groups.iter().all(|g| {
                    has_name(g)
                        && g["opers"]
                            .as_array()
                            .is_some_and(|rows| !rows.is_empty() && rows.iter().all(has_name))
                })
            }),
        "作业的替代组需要组名和可选干员"
    );
    let actions = |v: &Value| {
        v.as_array()
            .is_some_and(|rows| rows.iter().all(Value::is_object))
    };
    if data["type"] == "SSS" || data["stages"].is_array() {
        let counts = |v: &Value| {
            v.as_object().is_some_and(|counts| {
                counts
                    .values()
                    .all(|n| n.as_u64().is_some_and(|n| n <= i32::MAX as u64))
            })
        };
        ensure!(
            data["equipment"].is_null()
                || data["equipment"].as_array().is_some_and(|items| {
                    items
                        .iter()
                        .all(|v| matches!(v.as_str(), Some("A" | "B" | "a" | "b")))
                }),
            "保全战术装备应为 A 或 B"
        );
        ensure!(
            counts(&data["tool_men"])
                && data["stages"].as_array().is_some_and(|a| !a.is_empty()
                    && a.iter().all(|v| {
                        v["stage_name"]
                            .as_str()
                            .is_some_and(|s| !s.trim().is_empty())
                            && v["strategies"].as_array().is_some_and(|items| {
                                items.iter().all(|strategy| {
                                    counts(&strategy["tool_men"])
                                        && strategy["location"].as_array().is_some_and(|xy| {
                                            xy.len() == 2
                                                && xy.iter().all(|n| {
                                                    n.as_i64()
                                                        .is_some_and(|n| i32::try_from(n).is_ok())
                                                })
                                        })
                                })
                            })
                            && v["draw_as_possible"].is_boolean()
                            && actions(&v["actions"])
                    })),
            "保全作业缺少职业人数、关卡或部署策略"
        );
    } else {
        ensure!(actions(&data["actions"]), "作业缺少有效的操作列表 actions");
    }
    Ok(())
}

pub fn read_file(file: &Path) -> Result<Value> {
    let info = file
        .metadata()
        .with_context(|| format!("找不到作业文件 · {}", file.display()))?;
    ensure!(
        info.is_file() && info.len() <= MAX_FILE,
        "请选择不超过 8 MB 的作业 JSON 文件"
    );
    parse_json(&fs::read(file)?)
}

pub(super) fn local_copy(data: &Value) -> Result<String> {
    let key = format!("{:x}", Sha256::digest(serde_json::to_vec(data)?));
    let file = home().join("copilot/local").join(format!("{key}.json"));
    if !file.is_file() || read(&file).as_ref() != Some(data) {
        write_json(&file, data)?;
    }
    Ok(format!("local://{key}"))
}

fn response(value: Value, id: u32) -> Result<Value> {
    ensure!(
        value["status_code"] == 200,
        "作业站 · {}",
        clip(value["message"].as_str().unwrap_or("请求未成功"), 120)
    );
    let mut data = value;
    ensure!(
        data["data"]["id"].is_null() || data["data"]["id"] == id,
        "作业站返回了其他编号的数据"
    );
    Ok(data["data"].take())
}

fn set_ids(value: &Value) -> Result<Vec<u32>> {
    let array = value.as_array().context("作业集格式有误")?;
    ensure!(
        !array.is_empty() && array.len() <= LIMIT,
        "作业集为空或超过 {LIMIT} 项"
    );
    array
        .iter()
        .map(|v| {
            if let Some(s) = v.as_str() {
                number(s)
            } else {
                number(&v.to_string())
            }
        })
        .collect()
}

pub struct Loader<'a> {
    pub runtime: &'a Runtime,
    pub stop: &'a AtomicBool,
    pub refresh: bool,
}

pub struct File {
    pub source: String,
    pub data: Value,
}

impl Loader<'_> {
    fn active(&self) -> Result<()> {
        ensure!(!self.stop.load(Ordering::Relaxed), "已取消作业导入");
        Ok(())
    }

    fn remote(&self, route: &str, id: u32) -> Result<Value> {
        let url = format!("{API}/{route}{id}");
        let result = update::remote_with_stop(&url, self.stop).context("无法连接作业站")?;
        self.active()?;
        response(result, id)
    }

    fn set(&self, id: u32) -> Result<(Vec<u32>, String)> {
        let cache = home().join("copilot").join(format!("s{id}.json"));
        if !self.refresh
            && let Some(v) = read(&cache)
        {
            // v0.3.2 stored a bare array.
            let ids = if v.is_array() { &v } else { &v["copilot_ids"] };
            if let Ok(numbers) = set_ids(ids) {
                return Ok((numbers, set_info(&v)));
            }
        }
        let value = self.remote("set/get?id=", id)?;
        let ids = set_ids(&value["copilot_ids"])?;
        let info = set_info(&value);
        self.active()?;
        write_json(
            &cache,
            &json!({"copilot_ids":ids, "name":value["name"], "description":value["description"]}),
        )?;
        Ok((ids, info))
    }

    fn get(&self, id: u32, path: &Path) -> Result<Value> {
        if !self.refresh
            && let Ok(data) = read_file(path)
        {
            return Ok(data);
        }
        let value = self.remote("copilot/get/", id)?;
        ensure!(
            value["type"] != "VIDEO",
            "这是视频投稿，请改用包含操作步骤的作业码"
        );
        ensure!(
            value["available"] != false,
            "该作业已不可用，请选择其他作业"
        );
        let content = value["content"].as_str().context("作业站未返回作业内容")?;
        let data = parse_json(content.as_bytes())?;
        self.active()?;
        write_json(path, &data)?;
        Ok(data)
    }

    pub fn expand(&self, source: &str) -> Result<(Vec<String>, String)> {
        self.active()?;
        if let Some(Code::Set(id)) = code(source)? {
            let (ids, note) = self.set(id).with_context(|| format!("作业集 s{id}"))?;
            return Ok((
                ids.into_iter().map(|i| format!("maa://{i}")).collect(),
                note,
            ));
        }
        Ok((vec![canonical(source)?], String::new()))
    }

    pub fn load(&self, input: &str, copy_local: bool) -> Result<File> {
        self.active()?;
        if input.trim_start().starts_with('{') {
            let data = parse_json(input.as_bytes())?;
            let source = local_copy(&data)?;
            return Ok(File { source, data });
        }
        let mut source = canonical(input)?;
        let file = path(self.runtime, &source)?;
        let data = if let Some(Code::One(id)) = code(&source)? {
            self.get(id, &file).with_context(|| format!("作业 {id}"))?
        } else {
            let data = read_file(&file)?;
            if copy_local && !source.starts_with("builtin://") && !source.starts_with("local://") {
                self.active()?;
                source = local_copy(&data)?;
            }
            data
        };
        Ok(File { source, data })
    }
}

fn set_info(value: &Value) -> String {
    ["name", "description"]
        .iter()
        .filter_map(|key| value[key].as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(|s| clip(s, 240))
        .collect::<Vec<_>>()
        .join(" · ")
}
