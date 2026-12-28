"""Exercise the real AsstAppendTask ABI without connecting to any device."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
from test_support import isolated_test
import uuid

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "dist/MaaMyGO.app/Contents/MacOS/MaaMyGO")).resolve()
defaults = {}
for row in (root / "assets/tasks.txt").read_text().splitlines():
    if row.startswith("@"):
        key, _, _, data = row[1:].split("|", 3)
        defaults[key] = json.loads(data)

with isolated_test() as (folder, env):
    installation = json.loads((folder / "installation.json").read_text())
    runtime = folder / "runtime" / installation["active"]["core"]
    scripts = runtime / "resource/copilot"
    video = folder / "fixture.mp4"
    subprocess.run(["ffmpeg","-loglevel","error","-f","lavfi","-i","color=black:s=1280x720:d=1","-pix_fmt","yuv420p",str(video)], check=True)
    ordinary = str(scripts / "OF-1_credit_fight.json")
    # A normal operation cannot serve as a Paradox simulation. Use a local
    # memory-stage file for both shapes of the Paradox queue parameter.
    paradox = folder / "paradox.json"
    paradox.write_text(json.dumps({"stage_name": "mem_12fce_1", "opers": [], "actions": []}))
    defaults["Copilot"]["filename"] = ordinary
    defaults["ParadoxCopilot"]["list"] = [str(paradox)]
    defaults["SSSCopilot"]["filename"] = str(next(scripts.glob("*/SSS_*.json")))
    defaults["VideoRecognition"]["filename"] = str(video)
    defaults["OperProgress"]["plans"] = [{"name":"芬","elite":1}]
    defaults["Custom"]["task_names"] = ["SS@Store@Begin"]
    defaults["Stock"]["plans"] = [{"item":"30012","target":20,"stage":"1-7"}]
    profiles = []
    for kind, params in defaults.items():
        profiles.append({"id":str(uuid.uuid4()),"name":kind,"device":{},"timers":[],
                         "tasks":[{"kind":kind,"enabled":True,"params":params}]})
    def scenario(name, kind, options, inherit=True):
        params = {**(defaults[kind] if inherit else {}), **options}
        profiles.append({"id":str(uuid.uuid4()),"name":name,"device":{},"timers":[],
                         "tasks":[{"kind":kind,"enabled":True,"params":params}]})

    # Non-default payloads emitted by the task editor, using local official fixtures only.
    scenario("Fight · no preset stage or count", "Fight",
             {"medicine":0, "stone":0, "medicine_expire_days":0}, inherit=False)
    scenario("Infrast · choose one facility", "Infrast",
             {"mode":0, "facility":["Trade"], "drones":"_NotUse"}, inherit=False)
    scenario("Mall · no shopping presets", "Mall",
             {"visit_friends":True, "shopping":False, "buy_first":[],
              "blacklist":[], "credit_fight":False}, inherit=False)
    scenario("Recruit · no preset tags", "Recruit", {
        "times":0, "select":[], "confirm":[], "refresh":False,
        "force_refresh":False, "set_time":False, "expedite":False
    }, inherit=False)
    for stage in ("Annihilation","Chernobog@Annihilation","LungmenOutskirts@Annihilation","LungmenDowntown@Annihilation"):
        scenario(f"Fight · {stage}", "Fight", {"stage":stage,"times":1})
    scenario("Rogue · fast flight","Roguelike",{"theme":"BlackFlow","mode":0,"blackflow_flight":True})
    scenario("Rogue · preparation flight","Roguelike",{"theme":"BlackFlow","mode":30003,"blackflow_prep_flight":True,
             "blackflow_start_animals":[],"blackflow_start_rewards":0})
    scenario("Recruit · minutes", "Recruit", {"recruitment_time":{"3":460,"4":540,"5":540,"6":540},
             "extra_tags_mode":1,"first_tags":["先锋干员","治疗"],"preserve_tags":["支援机械","控场"],
             "level3_recruitment_permit_reserve":8})
    scenario("Recruit · read only", "Recruit", {"times":0})
    scenario("Recruit · independent recognition", "Recruit", {
        "times":0,"select":[],"confirm":[],"set_time":False,"refresh":False,
        "force_refresh":False,"expedite":False,"report_to_penguin":False,"report_to_yituliu":False
    }, inherit=False)
    scenario("Recruit · concurrent limit", "Recruit", {"times":3, "recruit_limit":2})
    scenario("Infrast · smart rest", "Infrast", {"mode":0,"facility":["Dorm"],"smart_rest":True,"dorm_notstationed_enabled":True})
    scenario("Infrast · rotation", "Infrast", {"mode":20000,"drones":"Chip","facility":["Reception","Trade","Mfg","Training"]})
    scenario("Infrast · plan", "Infrast", {"mode":10000,"filename":"builtin://153_layout_3_times_a_day.json","plan_index":1})
    scenario("Infrast · synergy", "Infrast", {"threshold":0.4,"drones":"Money","fiammetta_recovery_enabled":True,
             "fiammetta_targets":["龙舌兰","但书"],"use_abyssal_hunter":True,"use_pinus_sylvestris":True})
    scenario("Mall · daily", "Mall", {"visit_friends_once":True,"credit_fight_once":True,"credit_fight":True,
             "formation_index":3,"only_buy_discount":True,"reserve_max_credit":True})
    scenario("OperProgress · roles", "OperProgress", {"plans":[{"name":"维什戴尔","role":"Sniper","elite":2,"skill_level":7,"skill_mastery":[0,0,3]},
             {"name":"芬","role":"Pioneer","skill_level":4}]})
    scenario("Copilot · batch", "Copilot", {"copilot_list":[{"filename":ordinary,"nav_name_override":"OF-1","is_raid":False}],
             "formation":True,"formation_index":1,"support_unit_usage":2,"support_unit_name":"艾雅法拉",
             "user_additional":[{"name":"芬","skill":1}]},False)
    scenario("Copilot · roster","Copilot",{"formation":True,"assist_operbox":True})
    stored=folder/"results"/profiles[-1]["id"]
    stored.mkdir(parents=True)
    (stored/"OperBox.json").write_text(json.dumps({"own_opers":[{"name":"芬","id":"char_123_fang","own":True,"level":55,"elite":1}]}))
    scenario("Paradox · batch", "ParadoxCopilot", {"list":[{"filename":str(paradox),"id":1}]})
    scenario("SingleStep · actions","SingleStep",{"subtype":"action","details":{"actions":[{"type":"SpeedUp"}]}})
    scenario("Stock · plan budget","Stock",{"plans":[{"item":"30012","target":30,"stage":"1-7","medicine":2,"stone":0}],"series":0})
    scenario("Custom · store", "Custom", {"params":{"event_shop":{"blacklist":["家具零件"]}}})
    scenario("Stronghold · badge","StrongholdProtocol",{"mode":"badge","target":6,"runs":2,"attempts":8})
    for theme, modes in [("Phantom",[0,1,4,6,7]), ("Mizuki",[4]), ("Sami",[4,5]), ("Sarkaz",[10001]),
                         ("JieGarden",[20001]), ("BlackFlow",[0,1,30001,30003])]:
        for mode in modes:
            opts={"theme":theme,"mode":mode,"difficulty":-1,"squad":"指挥分队","roles":"稳扎稳打",
                  "core_char_list":[{"name":"维什戴尔","use_support":True},{"name":"芬","use_support":False}]}
            if mode==4: opts.update(collectible_mode_start_list={"hot_water":True,"shield":True},collectible_mode_squad="指挥分队")
            if mode==5: opts.update(expected_collapsal_paradigms=["去量化"],check_collapsal_paradigms=True)
            if mode==20001: opts.update(find_playTime_target=1)
            if theme=="BlackFlow":
                if mode==30003:
                    opts.update(blackflow_start_animals=["swaddled_cat","swaddled_feathered_serpent"],blackflow_start_rewards=65,
                                blackflow_start_utopia=True,blackflow_start_reward_priority=["unnumbered_item","pegasus"])
                else:
                    opts.update(blackflow_strategy={0:"ending1",1:"investment",30001:"baby_animal"}[mode],blackflow_cultivation_target="swaddled_cat")
            scenario(f"Rogue · {theme} {mode}","Roguelike",opts)
    for mode in [1,16,32,48]:
        scenario(f"Reclamation · {mode}","Reclamation",{"theme":"Tales" if mode==1 else "RelaunchAnchor","mode":mode,"tools_to_craft":["荧光棒"]})
    cached = folder / "copilot"
    cached.mkdir()
    (cached / "42.json").write_bytes(Path(ordinary).read_bytes())
    (cached / "s14.json").write_text("[42]")
    scenario("Copilot · cached URIs","Copilot",{"copilot_list":[{"filename":"maa://42"},{"filename":"maa://s14"}]},False)
    for client in ["Official","Bilibili","YoStarEN","YoStarJP","YoStarKR","txwy"]:
        profiles.append({"id":str(uuid.uuid4()),"name":client,"device":{"client":client,"touch":"MacPlayTools"},"timers":[],
                         "tasks":[{"kind":"StartUp","enabled":True,"params":{}}]})
    # Exercise actual current activity codes from the same snapshot the GUI uses.
    # Empty periods are valid. Never force an expired stage into a later test.
    ota = installation["active"].get("ota")
    if ota:
        feed = json.loads((folder / "ota" / ota / "gui/StageActivityV2.json").read_text())
        now = datetime.now(timezone.utc).replace(tzinfo=None)
        for client in ["Official", "Bilibili", "YoStarEN", "YoStarJP", "YoStarKR", "txwy"]:
            groups = feed.get("Official" if client == "Bilibili" else client, {}).get("sideStoryStage", {})
            stages = []
            for group in groups.values() if isinstance(groups,dict) else groups:
                for row in group.get("Stages", []):
                    a = row.get("Activity", group.get("Activity", {}))
                    try:
                        start, end = (datetime.strptime(a[k], "%Y/%m/%d %H:%M:%S")
                                      for k in ("UtcStartTime", "UtcExpireTime"))
                    except (KeyError, ValueError):
                        continue
                    if start <= now <= end and row.get("Value"):
                        stages.append(row["Value"])
            if stages:
                profiles.append({"id":str(uuid.uuid4()),"name":f"{client} 活动 {' '.join(stages)}",
                                 "device":{"client":client},"timers":[],
                                 "tasks":[{"kind":"Fight","enabled":True,
                                            "params":{**defaults["Fight"],"stage":stage}}
                                           for stage in stages]})
    (folder/"settings.json").write_text(json.dumps({"profiles":profiles},ensure_ascii=False))
    failures = []
    for p in profiles:
        r = subprocess.run([binary,"--verify",p["name"]],env=env, cwd=folder,
                           text=True,capture_output=True,timeout=60)
        ok = not r.returncode and "队列验证通过" in r.stdout
        print(p["name"],"OK" if ok else r.stderr[-600:],flush=True)
        if not ok:
            failures.append(p["name"])
    if failures:
        raise SystemExit(f"Core rejected {failures}")
    print(f"{len(profiles)} offline checks passed")
