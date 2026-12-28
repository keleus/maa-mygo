//! Public, read-only search. Only the selected operation is fetched into the
//! execution cache. No account, session, device or roster data is sent.
use super::{
    Maps,
    source::{API, clip},
};
use anyhow::{Context, Result, ensure};
use serde_json::{Value, json};
use std::io::Read;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Filter {
    #[default]
    Stage,
    Document,
    Operator,
    Set,
}
impl Filter {
    pub fn title(self) -> &'static str {
        match self {
            Self::Stage => "关卡",
            Self::Document => "标题和说明",
            Self::Operator => "干员",
            Self::Set => "作业集",
        }
    }
    pub fn hint(self) -> &'static str {
        match self {
            Self::Stage => "关卡编号，如 1-7",
            Self::Document => "输入作业标题或关键词",
            Self::Operator => "干员名，多个用逗号分隔",
            Self::Set => "作业集名称，如 巴别塔",
        }
    }
}

pub struct Listing {
    pub code: String,
    pub name: String,
    pub detail: String,
}

pub struct Page {
    pub number: u32,
    pub total: u64,
    pub next: bool,
    pub rows: Vec<Listing>,
}

const PAGE_SIZE: usize = 12;

pub(crate) fn parse(filter: Filter, page: u32, data: &Value) -> Result<Page> {
    ensure!(
        data["status_code"] == 200,
        "作业站 · {}",
        clip(data["message"].as_str().unwrap_or("搜索失败"), 120)
    );
    let data = &data["data"];
    let list = data["data"].as_array().context("未收到有效的作业列表")?;
    let mut rows = Vec::new();
    for item in list.iter().take(PAGE_SIZE) {
        let Some(id) = item["id"]
            .as_u64()
            .filter(|n| (1..=u32::MAX as u64).contains(n))
        else {
            continue;
        };
        if item["available"] == false || item["status"].as_str().is_some_and(|v| v != "PUBLIC") {
            continue;
        }
        let text = |k: &str| clip(item[k].as_str().unwrap_or_default().trim(), 48);
        if filter == Filter::Set {
            let Some(ids) = item["copilot_ids"].as_array().filter(|a| !a.is_empty()) else {
                continue;
            };
            rows.push(Listing {
                code: format!("s{id}"),
                name: text("name"),
                detail: format!("{} 份 · {} · s{id}", ids.len(), text("creator")),
            });
        } else {
            if item["type"] == "VIDEO" {
                continue;
            }
            let Some(doc) = item["content"]
                .as_str()
                .and_then(|s| serde_json::from_str::<Value>(s).ok())
            else {
                continue;
            };
            let Some(stage) = doc["stage_name"].as_str() else {
                continue;
            };
            let rating = if item["not_enough_rating"] == false
                && let Some(score) = item["rating_level"].as_u64()
            {
                format!(" · {score} 分")
            } else {
                String::new()
            };
            let title = doc["doc"]["title"]
                .as_str()
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .unwrap_or(stage);
            rows.push(Listing {
                code: id.to_string(),
                name: clip(title, 100),
                detail: format!("{} · #{id}{rating}", text("uploader")),
            });
        }
    }
    Ok(Page {
        number: page,
        total: data["total"].as_u64().unwrap_or(rows.len() as u64),
        next: data["has_next"] == true,
        rows,
    })
}

pub(super) fn client() -> Result<reqwest::blocking::Client> {
    Ok(reqwest::blocking::Client::builder()
        .user_agent(concat!("maa-mac/", env!("CARGO_PKG_VERSION")))
        .timeout(std::time::Duration::from_secs(15))
        .redirect(reqwest::redirect::Policy::none())
        .build()?)
}

impl Maps {
    pub fn search(&self, filter: Filter, input: &str, page: u32) -> Result<Page> {
        let input = input.trim();
        ensure!(
            input.chars().count() <= 120 && !input.is_empty() && page > 0,
            "请输入 1 至 120 个字符的搜索内容"
        );
        let client = client()?;
        let request = if filter == Filter::Set {
            client
                .post(format!("{API}/set/query"))
                .json(&json!({"page":page,"limit":PAGE_SIZE,"keyword":input,"desc":true}))
        } else {
            let (key, value) = match filter {
                Filter::Stage => {
                    let code = crate::stages::normalize(input);
                    let id = self.stage_id(&code).with_context(|| {
                        format!("地图资源未收录「{code}」，请同步资源或改用标题搜索")
                    })?;
                    ("levelKeyword", id.to_owned())
                }
                Filter::Operator => ("operator", input.replace('，', ",")),
                Filter::Document => ("document", input.to_owned()),
                Filter::Set => unreachable!(),
            };
            let mut url = reqwest::Url::parse(&format!("{API}/copilot/query"))?;
            url.query_pairs_mut()
                .append_pair(key, &value)
                .append_pair("limit", &PAGE_SIZE.to_string())
                .append_pair("page", &page.to_string())
                .append_pair("desc", "true")
                .append_pair("orderBy", "hot")
                .append_pair("type", "PRTS");
            client.get(url)
        };
        let mut bytes = Vec::new();
        const MAX: u64 = 8 << 20;
        request
            .send()
            .context("无法连接作业站")?
            .error_for_status()?
            .take(MAX + 1)
            .read_to_end(&mut bytes)?;
        ensure!(
            bytes.len() as u64 <= MAX,
            "作业站返回的数据过大，请换个关键词"
        );
        parse(filter, page, &serde_json::from_slice(&bytes)?)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn public_search_filters_videos_and_hidden_entries_and_keeps_order() {
        let body = json!({"status_code":200,"data":{"total":45,"has_next":true,"data":[
            {"id":4,"content":json!({"stage_name":"双人","doc":{"title":"试用"}}).to_string(),"uploader":"作者","not_enough_rating":false,"rating_level":8},
            {"id":5,"content":"{}","type":"VIDEO"},
            {"id":6,"content":"bad"},
            {"id":7,"available":false,"content":"{}"},
            {"id":8,"content":json!({"stage_name":"1-7"}).to_string()}]}});
        let result = parse(Filter::Stage, 2, &body).unwrap();
        assert_eq!((result.number, result.next, result.total), (2, true, 45));
        assert_eq!(result.rows.len(), 2);
        assert_eq!(&result.rows[0].name, "试用");
        assert!(result.rows[0].detail.contains("8 分"));
        assert_eq!(&result.rows[1].name, "1-7");
        let set = parse(
            Filter::Set,
            1,
            &json!({"status_code":200,"data":{"data":[
            {"id":3,"name":"一组","creator":"作者","copilot_ids":[2,3,2]}]}}),
        )
        .unwrap();
        assert_eq!(set.rows[0].code, "s3");
        assert!(set.rows[0].detail.contains("3 份"));
        assert!(parse(Filter::Stage, 1, &json!({"status_code":404})).is_err());
    }

    #[test]
    #[ignore = "explicitly requests public search results from the operation site"]
    fn public_search_live() {
        let maps = Maps::from_overview(&json!({"a":{"stageId":"main_01-07","code":"1-7"}}));
        for (filter, term) in [
            (Filter::Stage, "1-7"),
            (Filter::Document, "巴别塔"),
            (Filter::Operator, "芬"),
            (Filter::Set, "巴别塔"),
        ] {
            let page = maps.search(filter, term, 1).unwrap();
            assert!(!page.rows.is_empty(), "{filter:?}");
            assert!(
                page.rows
                    .iter()
                    .all(|row| row.code.starts_with('s') == (filter == Filter::Set))
            );
            println!("{filter:?} · {} · {}", page.total, page.rows[0].name);
        }
    }
}
