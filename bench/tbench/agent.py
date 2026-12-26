"""Harbor installed-agent entry points for Wingman."""

import shlex
from hashlib import file_digest
from pathlib import Path

from harbor.agents.installed.acp import AcpAgent, DistributionKind
from harbor.agents.installed.base import with_prompt_template
from harbor.models.trial.paths import EnvironmentPaths


class WingmanAgent(AcpAgent):
    """Install a pinned Wingman release and run its ACP stdio server."""

    def __init__(self, *args, **kwargs):
        if "registry_entry" not in kwargs:
            kwargs.setdefault("registry_entry_path", Path(__file__).with_name("agent.json"))
        kwargs.setdefault("auth_policy", "disabled")
        kwargs.setdefault("permission_mode", "allow")
        kwargs.setdefault("distribution_preference", "binary")
        super().__init__(*args, **kwargs)

    def _build_dependencies_command(self, kind: DistributionKind) -> str:
        # Harbor 0.25 installs this package separately inside every sandbox.
        # Its runner still imports acp.text_block.
        command = super()._build_dependencies_command(kind)
        return command.replace(" agent-client-protocol\n", " agent-client-protocol==0.12.1\n")


class LocalWingmanAgent(WingmanAgent):
    """Use the checkout's ACP v2 client with Harbor's trajectory reader."""

    binaries = Path(__file__).resolve().parents[1] / "jobs/bin"
    binary = binaries / "wingman-linux"
    remote = "/opt/wingman"
    runner = "/opt/wingman-bench"

    def __init__(self, *args, **kwargs):
        with self.binary.open("rb") as source:
            digest = file_digest(source, "sha256").hexdigest()
        super().__init__(
            *args,
            registry_entry={
                "id": "wingman",
                "name": "Wingman",
                "version": f"local-{digest[:12]}",
                "description": "Wingman built from the current checkout",
                "distribution": {"local": {"cmd": self.remote, "args": ["acp"]}},
            },
            distribution_preference="local",
            **kwargs,
        )

    async def install(self, environment):
        # Harbor 0.25's Python client only speaks ACP v1. Neither uv nor a
        # package manager is needed for the two native binaries.
        await environment.upload_file(source_path=self.binary, target_path=self.remote)
        await environment.upload_file(
            source_path=self.binaries / "runner-linux", target_path=self.runner
        )
        await self.exec_as_root(environment, command=f"chmod 755 {self.remote} {self.runner}")
        self._selected_distribution_kind = "local"

    @with_prompt_template
    async def run(self, instruction, environment, context):
        self._last_instruction = instruction
        model = self.model_name.split("/")[-1]
        await self.exec_as_agent(
            environment,
            command=shlex.join(
                [self.runner, self.remote, str(EnvironmentPaths.agent_dir), instruction]
            ),
            env={
                "WINGMAN_MODEL": model,
                "WINGMAN_MODEL_COMPLEX": model,
                "WINGMAN_MODEL_UTILITY": model,
            },
        )
