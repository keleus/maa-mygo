//! The standalone screen deliberately owns no queue selection. Its task is
//! snapshotted only when the user chooses Run, Verify or Add to queue.
mod site;
mod view;
use super::*;
use crate::copilot::{self, Book, Builtin, Code, Kind, Loader, Preview};
use crate::update::Runtime;
use serde_json::Value;
use std::sync::{
    Arc,
    atomic::{AtomicBool, AtomicUsize, Ordering},
};

pub(super) const LIST: &str = "@battle";
const INPUT: &str = "aux-battle";
const SEARCH: &str = "aux-builtin";

#[derive(Clone, Debug, PartialEq)]
pub(super) enum Action {
    Paste,
    Submit,
    Import(Vec<String>),
    Files,
    FromQueue,
    FromVideo,
    Cancel,
    Mode(bool),
    Library,
    Browse,
    Filter(copilot::search::Filter),
    Search(u32),
    Old,
    Pick(String),
    Inspect(bool),
    Additional,
    Select(usize),
    Check(usize),
    Only,
    All(bool),
    Clear(bool),
    Remove(usize),
    Raid(usize),
    Move(usize, usize),
    AsSingle,
    Append(bool),
    Snapshot,
    Run(bool),
    Refresh,
    Restore,
    Map,
    Video,
    Web,
    Copy,
    Rate(u32, bool),
}

enum Load {
    Add,
    Queue(Value),
    Refresh,
    Restore,
}

#[derive(Clone, Copy, PartialEq, Default)]
enum Browser {
    #[default]
    Closed,
    Builtin,
    Site,
}

#[derive(Default)]
pub(super) struct ImportProgress {
    stop: AtomicBool,
    read: AtomicUsize,
    total: AtomicUsize,
}

impl ImportProgress {
    fn label(&self) -> String {
        let read = self.read.load(Ordering::Acquire);
        let total = self.total.load(Ordering::Relaxed);
        if total > 1 {
            format!("正在读取作业 · 已完成 {read} / {total} 份")
        } else {
            "正在读取作业和关卡信息…".into()
        }
    }
}

struct PreviewRequest {
    runtime: Runtime,
    source: String,
    result: Option<Result<Preview>>,
    // Replacing the selection drops the previous task, including its writeback.
    _job: gpui::Task<()>,
}

#[derive(Default)]
pub(super) struct State {
    pub(super) selected: usize,
    pub(super) list_scroll: ScrollHandle,
    details_scroll: ScrollHandle,
    browser: Browser,
    site: site::Search,
    old: bool,
    pub(super) builtins: Option<(Runtime, Vec<Builtin>)>,
    loading_library: Option<Runtime>,
    options: bool,
    preview: Option<PreviewRequest>,
    pub(super) loading: Option<Arc<ImportProgress>>,
    note: String,
    pub(super) error: Option<String>,
    rating: Option<u32>,
    rated: std::collections::HashSet<u32>,
}

impl State {
    #[cfg(feature = "ui-smoke")]
    pub(super) fn show_search_fixture(&mut self, data: &Value) -> Result<()> {
        let page = copilot::search::parse(self.site.filter, 1, data)?;
        self.site.result = Some(Ok(page));
        Ok(())
    }

    #[cfg(feature = "ui-smoke")]
    pub(super) fn site_result_ready(&self) -> bool {
        self.site.result.as_ref().is_some_and(|r| {
            r.as_ref()
                .is_err_and(|e| e.to_string().contains("地图资源未收录"))
        })
    }

    pub(super) fn cancel(&mut self) {
        self.site.loading = None;
        if let Some(stop) = self.loading.take() {
            stop.stop.store(true, Ordering::Relaxed);
        }
    }

    fn inspect(&mut self, index: usize) {
        self.selected = index;
        self.details_scroll = ScrollHandle::new();
        self.options = false;
        self.browser = Browser::Closed;
        self.site.loading = None;
    }

    pub(super) fn preview(&self) -> Option<&Preview> {
        self.preview.as_ref()?.result.as_ref()?.as_ref().ok()
    }
}

impl Drop for State {
    fn drop(&mut self) {
        self.cancel();
    }
}

fn act(action: Action) -> Act {
    Act::Battle(action)
}

impl Desktop {
    fn load_preview(&mut self, current: Option<String>, cx: &mut Context<Self>) {
        let Some(source) = current else {
            self.battle.preview = None;
            return;
        };
        let runtime = &self.service.installed.active;
        if self
            .battle
            .preview
            .as_ref()
            .is_some_and(|p| &p.runtime == runtime && p.source == source)
        {
            return;
        }
        let rt = runtime.clone();
        let maps = self.index.maps.clone();
        let name = source.clone();
        let job = cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { Preview::read(&rt, &maps, &name) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if let Some(request) = ui.battle.preview.as_mut() {
                    request.result = Some(result);
                    cx.notify();
                }
            });
        });
        self.battle.preview = Some(PreviewRequest {
            runtime: runtime.clone(),
            source,
            result: None,
            _job: job,
        });
    }

    fn save_book(&mut self, book: Book) -> Result<()> {
        let mut next = self.settings.clone();
        next.current_mut().copilot = book;
        next.save(&home())?;
        self.settings = next;
        Ok(())
    }

    pub(super) fn battle_edit(&mut self, edit: Edit) -> Result<()> {
        let mut book = self.profile().copilot.clone();
        book.edit(edit)?;
        self.save_book(book)?;
        self.close_dropdown();
        self.inputs
            .retain(|k, _| k == INPUT || k == SEARCH || k == site::QUERY || k == "battle-nav");
        Ok(())
    }

    pub(super) fn battle_input_changed(&mut self) {
        self.battle.cancel();
        self.battle.error = None;
    }

    fn start_load(
        &mut self,
        inputs: Vec<Value>,
        multi: bool,
        action: Load,
        cx: &mut Context<Self>,
    ) {
        self.battle.cancel();
        let token = Arc::new(ImportProgress::default());
        self.battle.loading = Some(token.clone());
        self.battle.error = None;
        self.battle.note.clear();
        let profile = self.profile().id;
        let runtime = self.service.installed.active.clone();
        let maps = self.index.maps.clone();
        let index = self.battle.selected;
        let original = self.profile().copilot.selected(index).cloned();
        let refresh = matches!(action, Load::Refresh);
        let restore = matches!(action, Load::Restore);
        cx.spawn(async move |weak, cx| {
            let progress = token.clone();
            let rt = runtime.clone();
            let result = cx
                .background_executor()
                .spawn(async move {
                    Loader {
                        runtime: &rt,
                        stop: &progress.stop,
                        refresh,
                    }
                    .batch_with_progress(
                        &maps,
                        &inputs,
                        multi,
                        true,
                        |read, total| {
                            progress.total.store(total, Ordering::Relaxed);
                            progress.read.store(read, Ordering::Release);
                        },
                    )
                })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if token.stop.load(Ordering::Relaxed)
                    || ui.page != Battle
                    || ui.profile().id != profile
                    || !ui
                        .battle
                        .loading
                        .as_ref()
                        .is_some_and(|t| Arc::ptr_eq(t, &token))
                {
                    return;
                }
                ui.battle.loading = None;
                let result = result.and_then(|batch| {
                    ensure!(
                        ui.service.installed.active == runtime,
                        "运行库已更换，请重新载入作业"
                    );
                    let mut book = ui.profile().copilot.clone();
                    let count = batch.rows.len();
                    let note = batch.note.clone();
                    let selected = if refresh || restore {
                        ensure!(
                            book.selected(index) == original.as_ref(),
                            "作业已更改，请重新选择"
                        );
                        let replace = original
                            .as_ref()
                            .filter(|_| refresh)
                            .map(|e| e.filename.as_str());
                        book.update_previews(&batch.rows, replace)?;
                        index
                    } else {
                        book.accept(batch, matches!(action, Load::Queue(_)))?
                    };
                    if let Load::Queue(options) = action {
                        book.options = options;
                        book.skip_additional = false;
                    }
                    ui.save_book(book)?;
                    ui.battle.inspect(selected);
                    ui.battle.list_scroll.scroll_to_item(selected);
                    ui.battle.preview = None;
                    ui.battle.note = if !note.is_empty() {
                        note
                    } else if refresh {
                        "已从作业站更新".into()
                    } else if restore {
                        format!("已补齐 {count} 份作业，请核对关卡和勾选项")
                    } else if ui.profile().copilot.multi {
                        format!("已添加 {count} 项")
                    } else {
                        String::new()
                    };
                    ui.inputs.remove(INPUT);
                    ui.inputs.remove(SEARCH);
                    ui.inputs.remove("battle-nav");
                    ui.inputs.remove("task-loop_times");
                    ui.close_dropdown();
                    Ok(())
                });
                if let Err(err) = result {
                    ui.battle.error = Some(format!("{err:#}"));
                }
                cx.notify();
            });
        })
        .detach();
    }

    fn import_text(&mut self, text: &str, cx: &mut Context<Self>) -> Result<()> {
        self.battle.cancel();
        let inputs = match copilot::inputs(text) {
            Ok(inputs) => inputs,
            Err(err) => {
                self.battle.error = Some(format!("{err:#}"));
                return Ok(());
            }
        };
        self.start_load(
            inputs.into_iter().map(Value::String).collect(),
            self.profile().copilot.multi,
            Load::Add,
            cx,
        );
        Ok(())
    }

    fn choose_scripts(&mut self, w: &mut Window, cx: &mut Context<Self>) {
        let profile = self.profile().id;
        let weak = cx.weak_entity();
        let paths = cx.prompt_for_paths(PathPromptOptions {
            files: true,
            directories: false,
            multiple: true,
            prompt: Some("导入作业".into()),
        });
        w.spawn(cx, async move |cx| {
            if let Ok(Ok(Some(paths))) = paths.await
                && !paths.is_empty()
            {
                let _ = cx.update(|w, cx| {
                    let _ = weak.update(cx, |ui, cx| {
                        if ui.profile().id == profile && ui.page == Battle {
                            ui.battle_files(&paths, w, cx);
                        }
                    });
                });
            }
        })
        .detach();
    }

    fn battle_files(
        &mut self,
        paths: &[std::path::PathBuf],
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let paths = paths
            .iter()
            .map(|p| p.to_string_lossy().into_owned())
            .collect();
        self.dispatch(act(Action::Import(paths)), w, cx);
    }

    fn load_library(&mut self, cx: &mut Context<Self>) {
        let runtime = self.service.installed.active.clone();
        if self
            .battle
            .builtins
            .as_ref()
            .is_some_and(|(r, _)| r == &runtime)
            || self.battle.loading_library.as_ref() == Some(&runtime)
        {
            return;
        }
        self.battle.loading_library = Some(runtime.clone());
        self.battle.builtins = None;
        let maps = self.index.maps.clone();
        cx.spawn(async move |weak, cx| {
            let rt = runtime.clone();
            let rows = cx
                .background_executor()
                .spawn(async move { copilot::library(&rt, &maps) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.battle.loading_library.as_ref() == Some(&runtime) {
                    ui.battle.loading_library = None;
                    ui.battle.builtins = Some((runtime, rows));
                    cx.notify();
                }
            });
        })
        .detach();
    }

    fn run_battle(&mut self, verify: bool, cx: &App) -> Result<()> {
        ensure!(
            self.service.installed.active.ready(),
            "请先在更新中心安装官方运行库"
        );
        ensure!(
            self.service.waiting.is_empty()
                && matches!(
                    self.service.active,
                    None | Some(Job::Update(Update::Auto(..), _))
                ),
            "请等当前操作结束后再开始，以免游戏界面发生变化"
        );
        self.check_loaded(cx)?;
        let run = self.profile().copilot.run(self.profile())?;
        crate::roster::preflight(run.id, &run.tasks, !verify)?;
        if !verify && run.device.needs_screen_capture() && !crate::permission::screen_granted() {
            anyhow::bail!("系统截图需要屏幕录制权限，请在初始化向导中授权或改用兼容截图");
        }
        self.service.enqueue(Job::Run(
            Box::new(run),
            if verify {
                Mode::BattleVerify
            } else {
                Mode::Battle
            },
        ))
    }

    fn check_loaded(&self, cx: &App) -> Result<()> {
        ensure!(self.battle.loading.is_none(), "请等待作业载入完成");
        ensure!(
            self.battle.error.is_none() && self.text_value(INPUT, cx).is_empty(),
            "请先载入新作业，或取消输入后使用上次的作业"
        );
        Ok(())
    }

    fn rate(&mut self, id: u32, like: bool, cx: &mut Context<Self>) -> Result<()> {
        ensure!(
            self.battle.rating.is_none() && !self.battle.rated.contains(&id),
            "这份作业已评价或正在提交"
        );
        ensure!(self.battle.preview().is_some_and(|p| copilot::code(&p.entry.filename).ok() == Some(Some(Code::One(id)))), "请重新选择作业");
        let profile = self.profile().id;
        self.battle.rating = Some(id);
        cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { copilot::rate(id, like) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.profile().id == profile && ui.battle.rating == Some(id) {
                    ui.battle.rating = None;
                    match result {
                        Ok(()) => {
                            ui.battle.rated.insert(id);
                            ui.service.log(format!("已评价作业 {id}"));
                        }
                        Err(e) => ui.service.fail(format!("评价提交失败 · {e:#}")),
                    }
                    cx.notify();
                }
            });
        })
        .detach();
        Ok(())
    }

    pub(super) fn battle_action(
        &mut self,
        action: Action,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<()> {
        use self::Action::*;
        self.close_dropdown();
        if action == FromVideo {
            let file = home()
                .join("results")
                .join(self.profile().id.to_string())
                .join("VideoRecognition.json");
            ensure!(file.is_file(), "请先识别一份录像");
            self.reset_fields();
            self.page = Battle;
            self.raw = false;
            self.adding_task = false;
            self.index.reload(&self.service.installed.active);
            self.start_load(vec![json!(file)], false, Load::Add, cx);
            return Ok(());
        }
        if action == FromQueue {
            let task = self.task().context("请先选择作业")?.clone();
            ensure!(copilot::is_task(&task.kind), "请选择作业任务");
            let (inputs, multi) = copilot::sources(&task);
            self.reset_fields();
            self.page = Battle;
            self.raw = false;
            self.adding_task = false;
            self.index.reload(&self.service.installed.active);
            if !task.params["filename"].is_string() && !multi {
                self.battle.browser = if task.kind == "SSSCopilot" {
                    Browser::Builtin
                } else {
                    Browser::Closed
                };
                return Ok(());
            }
            let options = copilot::options_from_queue(&task);
            self.start_load(inputs, multi, Load::Queue(options), cx);
            return Ok(());
        }
        ensure!(self.page == Battle, "请打开自动战斗");
        let mut book = self.profile().copilot.clone();
        let index = self.battle.selected;
        let mut selected = index;
        let mut inspect = false;
        match action {
            Paste => {
                #[cfg(feature = "ui-smoke")]
                if model::background_test() {
                    let raw = std::fs::read_to_string(home().join("test-clipboard"))?;
                    return self.import_text(&raw, cx);
                }
                let raw = cx
                    .read_from_clipboard()
                    .and_then(|item| item.text())
                    .context("剪贴板中没有作业码或 JSON 文本")?;
                return self.import_text(&raw, cx);
            }
            Submit => return self.import_text(&self.text_value(INPUT, cx), cx),
            Files => {
                self.choose_scripts(w, cx);
                return Ok(());
            }
            Import(paths) => {
                self.start_load(
                    paths.into_iter().map(Value::String).collect(),
                    book.multi,
                    Load::Add,
                    cx,
                );
                return Ok(());
            }
            Refresh => {
                let row = book.selected(index).context("请先选择作业")?;
                let id = row.site_id().context("仅在线作业可以刷新")?;
                let action = if row.needs_download() {
                    Load::Restore
                } else {
                    Load::Refresh
                };
                self.start_load(vec![json!(format!("maa://{id}"))], false, action, cx);
                return Ok(());
            }
            Restore => {
                let sources = book.missing_sources();
                ensure!(!sources.is_empty(), "没有需要下载的作业");
                self.start_load(sources, true, Load::Restore, cx);
                return Ok(());
            }
            Cancel => {
                self.battle.cancel();
                self.inputs.remove(INPUT);
                self.battle.error = None;
                return Ok(());
            }
            Library => {
                self.battle.cancel();
                self.battle.browser = if self.battle.browser == Browser::Builtin {
                    Browser::Closed
                } else {
                    Browser::Builtin
                };
                self.inputs.remove(SEARCH);
                return Ok(());
            }
            Browse => {
                self.battle.cancel();
                self.inputs.remove(site::QUERY);
                self.battle.browser = if self.battle.browser == Browser::Site {
                    Browser::Closed
                } else {
                    Browser::Site
                };
                return Ok(());
            }
            Filter(filter) => {
                self.battle.site = Default::default();
                self.battle.site.filter = filter;
                self.inputs.remove(site::QUERY);
                return Ok(());
            }
            Search(page) => return self.search_site(page, cx),
            Old => {
                self.battle.old = !self.battle.old;
                return Ok(());
            }
            Pick(name) => {
                self.start_load(vec![json!(name)], false, Load::Add, cx);
                return Ok(());
            }
            Inspect(options) => {
                self.battle.options = options;
                self.inspector_scroll = ScrollHandle::new();
                return Ok(());
            }
            Additional => {
                book.skip_additional = !book.skip_additional;
            }
            Select(i) => {
                ensure!(i < book.items.len(), "列表已更新");
                self.inputs.remove("battle-nav");
                self.battle.inspect(i);
                return Ok(());
            }
            Mode(multi) => {
                book.multi = multi;
                selected = index.min(book.items.len().saturating_sub(1));
                inspect = true;
            }
            Check(i) => {
                let row = book.items.get_mut(i).context("列表已更新")?;
                row.checked = !row.checked;
            }
            Only => {
                ensure!(index < book.items.len(), "请先选择一份作业");
                for (i, row) in book.items.iter_mut().enumerate() {
                    row.checked = i == index;
                }
            }
            All(on) => {
                for row in &mut book.items {
                    row.checked = on;
                }
            }
            Clear(only_unchecked) => {
                book.items.retain(|row| only_unchecked && row.checked);
                selected = 0;
                inspect = true;
            }
            Remove(i) => {
                ensure!(i < book.items.len(), "列表已更新");
                book.items.remove(i);
                selected = (index - usize::from(index > i)).min(book.items.len().saturating_sub(1));
                inspect = true;
            }
            Raid(i) => {
                let row = book.items.get_mut(i).context("列表已更新")?;
                ensure!(row.kind == Kind::Normal, "仅普通作业可以选择突袭");
                row.is_raid = !row.is_raid;
            }
            Move(from, to) => {
                ensure!(
                    from < book.items.len() && to < book.items.len(),
                    "列表已更新"
                );
                let row = book.items.remove(from);
                book.items.insert(to, row);
                selected = to;
                inspect = true;
            }
            AsSingle => {
                book.single = Some(book.items.get(index).context("请先选择作业")?.clone());
                book.multi = false;
                inspect = true;
            }
            Append(raid) => {
                let mut row = book.single.clone().context("请先导入单份作业")?;
                row.checked = true;
                row.is_raid = row.kind == Kind::Normal && raid;
                book.multi = true;
                selected = book.items.len();
                book.items.push(row);
                inspect = true;
            }
            Snapshot => {
                self.check_loaded(cx)?;
                let mut task = book.task()?;
                task.enabled = false;
                let mut next = self.settings.clone();
                next.current_mut().tasks.push(task);
                next.save(&home())?;
                self.settings = next;
                self.service.log("已添加到任务队列，默认关闭");
                self.battle.note = "已加入任务队列，默认关闭".into();
                return Ok(());
            }
            Run(verify) => return self.run_battle(verify, cx),
            Rate(id, like) => return self.rate(id, like, cx),
            Map | Video | Web | Copy => {
                let row = book.selected(index).context("请先选择作业")?;
                if action == Map || action == Video {
                    let preview = self
                        .battle
                        .preview()
                        .filter(|p| p.entry.filename == row.filename)
                        .context("请先载入作业")?;
                    if action == Map {
                        cx.open_url(&preview.map_url());
                    } else {
                        let id = preview.video.as_ref().context("此作业没有视频编号")?;
                        cx.open_url(&format!("https://www.bilibili.com/video/{id}"));
                    }
                } else if let Some(id) = row.site_id() {
                    if action == Copy {
                        cx.write_to_clipboard(ClipboardItem::new_string(format!("prts://{id}")));
                        self.service.log("已复制作业码");
                    } else {
                        cx.open_url(&format!("{}operation/{id}", copilot::SITE));
                    }
                }
                return Ok(());
            }
            FromQueue | FromVideo => unreachable!(),
        }
        self.save_book(book)?;
        if inspect {
            self.battle.cancel();
            self.battle.inspect(selected);
            self.battle.note.clear();
            self.battle.error = None;
            self.inputs.remove("battle-nav");
            self.inputs.remove("task-loop_times");
            self.inputs.remove(INPUT);
            self.battle.list_scroll.scroll_to_item(selected);
        }
        Ok(())
    }
}
