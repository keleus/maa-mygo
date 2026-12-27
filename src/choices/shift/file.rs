//! Edit only the JSON tokens that changed. Room data, arbitrary extension
//! fields, key order, whitespace and even repeated time strings elsewhere stay intact.
use super::{Plan, ShiftTime};
use anyhow::{Context, Result, ensure};
use serde::Deserialize;
use serde_json::value::RawValue;
use std::{collections::HashMap, fs, io::Write, path::Path};

#[derive(Deserialize)]
struct Document<'a> {
    #[serde(borrow)]
    plans: Vec<&'a RawValue>,
}

pub(super) fn render(source: &str, plans: &[Plan]) -> Result<String> {
    let raw: Document = serde_json::from_str(source)?;
    ensure!(raw.plans.len() == plans.len(), "排班方案数量有误");
    let mut result = String::with_capacity(source.len());
    let mut cursor = 0;
    // Borrowed RawValues refer to slices of the input, in document order.
    let mut replace = |old: &str, new: &str| -> Result<()> {
        let range = source.substr_range(old).context("无法定位排班时段")?;
        result.push_str(&source[cursor..range.start]);
        result.push_str(new);
        cursor = range.end;
        Ok(())
    };
    for (raw, plan) in raw.plans.iter().zip(plans) {
        let object = raw.get();
        let fields: HashMap<String, &RawValue> = serde_json::from_str(object)?;
        let period = fields.get("period").map(|v| v.get());
        let old: Option<Vec<[&RawValue; 2]>> = serde_json::from_str(period.unwrap_or("null"))?;
        let old = old.unwrap_or_default();
        if old.len() == plan.periods.len() {
            for (pair, edited) in old.iter().zip(&plan.periods) {
                for (side, raw) in pair.iter().enumerate() {
                    let text: String = serde_json::from_str(raw.get())?;
                    let time = edited[side];
                    if ShiftTime::from_file(&text, side == 1)
                        .is_none_or(|t| t.clock() != time.clock())
                    {
                        replace(raw.get(), &serde_json::to_string(&time.to_string())?)?;
                    }
                }
            }
        } else {
            // Adding/removing a row only changes this plan's period array.
            let rows: Vec<_> = plan
                .periods
                .iter()
                .map(|[a, b]| [a.to_string(), b.to_string()])
                .collect();
            let value = serde_json::to_string(&rows)?;
            if let Some(previous) = period {
                replace(previous, &value)?;
            } else {
                let after = &object[1..];
                let indent = &after[..after.len() - after.trim_start().len()];
                let comma = if fields.is_empty() { "" } else { "," };
                replace(
                    &object[..1],
                    &format!("{{{indent}\"period\": {value}{comma}"),
                )?;
            }
        }
    }
    result.push_str(&source[cursor..]);
    serde_json::from_str::<&RawValue>(&result).context("生成的排班表格式有误")?;
    Ok(result)
}

pub(super) fn write(path: &Path, text: &str, original: Option<&str>) -> Result<()> {
    let dir = path.parent().context("排班表没有上级目录")?;
    fs::create_dir_all(dir)?;
    let mut file = tempfile::NamedTempFile::new_in(dir)?;
    file.write_all(text.as_bytes())?;
    file.as_file().sync_all()?;
    if let Some(before) = original {
        let meta = fs::metadata(path).context("找不到排班表副本")?;
        ensure!(!meta.permissions().readonly(), "排班表副本为只读文件");
        file.as_file().set_permissions(meta.permissions())?;
        ensure!(
            meta.len() == before.len() as u64 && fs::read_to_string(path)? == before,
            "排班表已在外部更改，请另存副本或重新打开"
        );
        file.persist(path)?;
    } else {
        file.persist_noclobber(path)?;
    }
    Ok(())
}
